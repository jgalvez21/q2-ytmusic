package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"q2-ytmusic/internal/q2"
	"q2-ytmusic/internal/tlsroots"
	"q2-ytmusic/internal/yt"
)

const (
	appID     = "ytmusic"
	relayAddr = "127.0.0.1:2318" // the loopback only; Jellyfin's relay has 2317
	libMaxAge = 24 * time.Hour
	listTTL   = 10 * time.Minute
)

// caps are the words of /tmp/q2-addon.caps this app uses (q2-pod's docs/internals.md#card-apps).
type caps struct {
	Pages, Window, Progress, Library, URLs, Fav, Now, Wake, WifiHold, Art, Field, Sleep bool
}

func readCaps(path string) caps {
	b, _ := os.ReadFile(path)
	var c caps
	for _, w := range strings.Fields(string(b)) {
		switch w {
		case "pages":
			c.Pages = true
		case "window":
			c.Window = true
		case "progress":
			c.Progress = true
		case "library":
			c.Library = true
		case "urls":
			c.URLs = true
		case "fav":
			c.Fav = true
		case "now":
			c.Now = true
		case "wake":
			c.Wake = true
		case "wifihold":
			c.WifiHold = true
		case "art":
			c.Art = true
		case "field":
			c.Field = true
		case "sleep":
			c.Sleep = true
		}
	}
	return c
}

// settings are the user's choices, in settings.json on the card.
type settings struct {
	Format string `json:"format"` // "m4a" (AAC) or "opus" for streaming
	Compat bool   `json:"compat"` // stream as ADTS AAC through the Q2's ffmpeg
	// Premium is the 256 kbps stream for a Premium account (premium.go); nil is on.
	Premium *bool `json:"premium,omitempty"`
	// Lyrics are left for Now Playing (songlyrics.go); nil is on.
	Lyrics *bool `json:"lyrics,omitempty"`
}

func (s settings) premiumOn() bool { return s.Premium == nil || *s.Premium }

// streamFormat is the format songs are made ready in.
func (s settings) streamFormat() string {
	if s.Format == "opus" && !s.Compat {
		return "opus"
	}
	return "m4a"
}

// auth is the saved sign-in, auth.json on the card (readable by the app alone).
type auth struct {
	Cookie   string    `json:"cookie"`
	AuthUser string    `json:"authuser,omitempty"`
	PageID   string    `json:"pageid,omitempty"`
	Account  string    `json:"account,omitempty"`
	At       time.Time `json:"at"` // when it was made
}

// libCache is the library as last fetched, library.json on the card, so Shuffle My Library starts
// at once and works through a restart.
type libCache struct {
	At    time.Time  `json:"at"`
	Songs []yt.Track `json:"songs"`
	Liked []yt.Track `json:"liked"`
}

// cardRetry is how long a cookies.txt that couldn't be checked waits for another try.
var cardRetry = 10 * time.Second

// loadPause is the rest between the library's pages while a song streams.
var loadPause = 3 * time.Second

type cachedList struct {
	title  string
	tracks []yt.Track
	at     time.Time
}

type daemon struct {
	dir, card, tmp string
	http           *http.Client

	mu        sync.Mutex
	set       settings
	au        auth
	client    *yt.Client
	streams   *yt.Streams
	lib       libCache
	loading   bool   // the library is being fetched
	loadN     int    // of Songs or, with loadLiked, of Liked Songs: fetched so far
	loadLiked bool   // Songs is in, Liked Songs is being fetched
	loadErr   string // the last fetch's failure
	lists     map[string]*cachedList
	pages     map[string]*cachedPage // Home, Explore and what they lead to (explore.go)
	sections  map[string]*section    // the library's albums, artists and podcasts (library.go)
	names     map[string]string      // the playlists those showed, by id
	signout   time.Time              // Sign Out pressed once: a second press within 5 s signs out
	stateKV   map[string]map[string]string
	quality   qualities      // what the relay gave the player (quality.go)
	ahead     atomic.Int64   // bytes the relay holds for the player (ahead.go)
	loads     sync.WaitGroup // library loads, library.json written too (the tests wait for them)
	came      atomic.Int64   // bytes of songs that came from YouTube since the start
	given     atomic.Int64   // and that the player took from the relay (stuck.go)
	linked    atomic.Bool    // Bluetooth headphones are linked (bluetooth.go)
	whole     atomic.Bool    // the song's last byte has come
	asked     atomic.Int64   // when the player last asked for a song's bytes, in Unix ms
	heard     heard          // what came of the song playing (heard.go)
	pace      pace           // whether the song plays at its speed (pace.go)
	state     *q2.State
	likedSet  map[string]bool
	inLib     map[string]bool // library changes made here since the library was fetched

	refused bool      // YouTube no longer takes the sign-in: the menu offers another
	toldAt  time.Time // when the card's log last said so
	renewed time.Time // when renewed cookies were last saved
	tell256 bool      // the log says when a song still gets 256 kbps with that sign-in

	cardTry time.Time // when cookies.txt last failed for want of a network

	signin *signin
	prem   *premium
	dl     *downloader
	q      *queuer
	heads  *heads
	out    outage
	covers *covers
	lyrics *songLyrics
	stop   chan struct{}
	exit   func() // ends the process, for a stop asked for on the Q2 (stop.go)
}

func newDaemon(dir, card, tmp string) *daemon {
	tlsroots.SetDateURL("https://music.youtube.com/")
	d := &daemon{dir: dir, card: card, tmp: tmp, http: tlsroots.Client(30 * time.Second),
		lists: map[string]*cachedList{}, stateKV: map[string]map[string]string{},
		state: &q2.State{Path: filepath.Join(tmp, "q2-"+appID+".state")}, stop: make(chan struct{}), exit: func() { os.Exit(0) }}
	os.MkdirAll(dir, 0o755)
	d.set = settings{Format: "m4a"}
	readJSON(d.path("settings.json"), &d.set)
	if d.set.Format != "opus" {
		d.set.Format = "m4a"
	}
	readJSON(d.path("auth.json"), &d.au)
	readJSON(d.path("library.json"), &d.lib)
	d.prem = &premium{d: d}
	d.rebuildClient()
	d.signin = &signin{d: d}
	d.dl = newDownloader(d)
	d.q = &queuer{d: d, moved: make(chan struct{}, 1)}
	d.heads = newHeads(d)
	d.covers = newCovers(d)
	d.lyrics = newSongLyrics(d)
	debug.FreeOSMemory() // library.json's text
	return d
}

func (d *daemon) path(name string) string { return filepath.Join(d.dir, name) }

func (d *daemon) caps() caps { return readCaps(filepath.Join(d.tmp, "q2-addon.caps")) }

// rebuildClient makes the client for the saved sign-in. Called with d.mu held or before serving.
func (d *daemon) rebuildClient() {
	c := d.newClient(d.au)
	c.Changed = func(cookie string) { d.renew(c, cookie) }
	if p, err := yt.LoadPlayers(d.path("players.json")); err != nil {
		log.Printf("players.json: %v (using the built-in clients)", err)
	} else {
		c.Players = p
	}
	d.client = c
	d.streams = &yt.Streams{C: c, Premium: d.prem.resolve}
	d.likedSet = map[string]bool{}
	for _, t := range d.lib.Liked {
		d.likedSet[t.ID] = true
	}
}

// apiBase points the clients at a fake YouTube, for the tests.
var apiBase string

func (d *daemon) newClient(a auth) *yt.Client {
	c := yt.New(d.http, a.Cookie, a.AuthUser, a.PageID)
	c.Now = tlsroots.Now
	if apiBase != "" {
		c.MusicBase, c.YTBase, c.Now = apiBase, apiBase, time.Now
	}
	return c
}

func (d *daemon) yt() (*yt.Client, *yt.Streams) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.client, d.streams
}

func (d *daemon) signedIn() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.au.Cookie != ""
}

func (d *daemon) settings() settings { d.mu.Lock(); defer d.mu.Unlock(); return d.set }

func (d *daemon) saveSettings(s settings) error {
	d.mu.Lock()
	d.set = s
	d.mu.Unlock()
	return writeJSON(d.path("settings.json"), s, 0o644)
}

// setAuth saves a sign-in (or, empty, signs out: the cookies, the library and the lists go).
func (d *daemon) setAuth(a auth) error {
	d.mu.Lock()
	d.au = a
	if a.Cookie == "" {
		d.lib = libCache{}
		d.lists = map[string]*cachedList{}
	}
	d.pages = nil // another account's Home
	d.sections = nil
	d.refused, d.loadErr = false, ""
	d.rebuildClient()
	d.mu.Unlock()
	d.prem.newAccount()
	if a.Cookie == "" {
		os.Remove(d.path("library.json"))
		return os.Remove(d.path("auth.json"))
	}
	return writeJSON(d.path("auth.json"), a, 0o600)
}

// renewEvery is how often cookies YouTube renews with nearly every answer are written to the card.
const renewEvery = time.Hour

// renew keeps the cookies YouTube renewed for c, the client in use. Those that prove the session
// (SIDTS) are saved at once.
func (d *daemon) renew(c *yt.Client, cookie string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.client != c || d.au.Cookie == "" {
		return
	}
	was, now := yt.ParseCookie(d.au.Cookie), yt.ParseCookie(cookie)
	d.au.Cookie = cookie
	save := time.Since(d.renewed) >= renewEvery
	for k, v := range now {
		save = save || was[k] != v && !strings.HasSuffix(k, "SIDCC")
	}
	if !save || exists(d.path("cookies.txt")) { // a new sign-in waits there
		return
	}
	d.renewed = time.Now()
	if err := writeJSON(d.path("auth.json"), d.au, 0o600); err != nil {
		log.Printf("auth.json: %v", err)
	}
}

// setState merges kv, the keys of one part of the app (the QR page's, the downloads' hold), into
// the status file the firmware reads.
func (d *daemon) setState(part string, kv map[string]string) {
	d.mu.Lock()
	if kv == nil {
		delete(d.stateKV, part)
	} else {
		d.stateKV[part] = kv
	}
	all := map[string]string{}
	for _, m := range d.stateKV {
		for k, v := range m {
			all[k] = v
		}
	}
	d.mu.Unlock()
	if err := d.state.Write(all); err != nil {
		log.Printf("state: %v", err)
	}
}

// noteErr handles YouTube refusing the cookies: the sign-in is kept (a network fault can look
// like one), but the menu offers to sign in again until a fetch works or a new one is in.
// An answer to c, a client no longer in use, says nothing of the sign-in there is now.
func (d *daemon) noteErr(c *yt.Client, err error) {
	if !errors.Is(err, yt.ErrSignedOut) {
		return
	}
	d.mu.Lock()
	if d.client != c {
		d.mu.Unlock()
		return
	}
	tell := !d.refused || time.Since(d.toldAt) > time.Hour
	d.refused = true
	if tell {
		d.toldAt, d.tell256 = time.Now(), true
	}
	au := d.au
	d.mu.Unlock()
	if tell {
		age := "of an unknown date"
		if !au.At.IsZero() {
			age = "made " + time.Since(au.At).Round(time.Minute).String() + " before"
		}
		d.cardLog("YouTube refused the sign-in: %s; a sign-in %s, %s; %s", plain(err), age, yt.CookieNames(au.Cookie), d.prem.last())
	}
}

// still256 notes in the card's log that a song got 256 kbps with a sign-in a list was refused:
// then the sign-in is good, and the fault is in how the lists are asked for.
func (d *daemon) still256(videoID string) {
	d.mu.Lock()
	tell := d.refused && d.tell256
	if tell {
		d.tell256 = false
	}
	d.mu.Unlock()
	if tell {
		d.cardLog("premium %s: 256 kbps though YouTube refused the sign-in for a list", videoID)
	}
}

// taken notes that YouTube took the sign-in of c.
func (d *daemon) taken(c *yt.Client) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.client == c {
		d.refused = false
	}
}

// library is the cached library; it starts a fetch when there is none or it is old.
func (d *daemon) library() libCache {
	d.mu.Lock()
	lib, loading, stale := d.lib, d.loading, time.Since(d.lib.At) > libMaxAge
	d.mu.Unlock()
	if !loading && stale && d.signedIn() {
		d.reloadLibrary()
	}
	return lib
}

// reloadLibrary fetches Songs and Liked Music in the background; the old copy serves meanwhile.
func (d *daemon) reloadLibrary() {
	d.mu.Lock()
	if d.loading {
		d.mu.Unlock()
		return
	}
	d.loading, d.loadN, d.loadLiked, d.loadErr = true, 0, false, ""
	c := d.client
	d.mu.Unlock()
	d.loads.Add(1)
	go func() {
		defer d.loads.Done()
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
		defer cancel()
		// each list counts its own: most liked songs are in Songs too, and would count twice
		progress := func(liked bool) func(int) {
			return func(n int) {
				d.mu.Lock()
				d.loadN, d.loadLiked = n, liked
				d.mu.Unlock()
				// thousands of songs are dozens of large pages: a song that streams meanwhile comes first
				if relaying.Load() > 0 {
					time.Sleep(loadPause)
				}
			}
		}
		songs, err := c.LibrarySongs(ctx, 0, progress(false))
		var liked []yt.Track
		if err == nil {
			liked, err = c.PlaylistTracks(ctx, "LM", 0, progress(true))
		}
		d.mu.Lock()
		d.loading = false
		if err != nil {
			if d.client == c {
				d.loadErr = errText(err)
			}
			again := d.client != c && d.au.Cookie != "" // signed in anew meanwhile
			d.mu.Unlock()
			d.noteErr(c, err)
			if again {
				d.reloadLibrary()
				return
			}
			log.Printf("library: %v", err)
			return
		}
		d.lib = libCache{At: time.Now(), Songs: songs, Liked: liked}
		if d.client == c {
			d.refused = false
		}
		d.likedSet = map[string]bool{}
		for _, t := range liked {
			d.likedSet[t.ID] = true
		}
		delete(d.lists, "lib")
		delete(d.lists, "liked")
		lib := d.lib
		d.mu.Unlock()
		if err := writeJSON(d.path("library.json"), lib, 0o644); err != nil {
			log.Printf("library.json: %v", err)
		}
		debug.FreeOSMemory() // the lists' JSON was several times their size
		log.Printf("library: %d songs, %d liked", len(songs), len(liked))
	}()
}

func (d *daemon) liked(id string) bool { d.mu.Lock(); defer d.mu.Unlock(); return d.likedSet[id] }

func (d *daemon) setLiked(id string, on bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if on {
		d.likedSet[id] = true
	} else {
		delete(d.likedSet, id)
	}
}

// errText is an error for the Q2's one-line message.
func errText(err error) string {
	var ae *yt.APIError
	switch {
	case errors.Is(err, yt.ErrSignedOut):
		return "YouTube refused the sign-in: sign in again"
	case errors.Is(err, context.DeadlineExceeded):
		return "YouTube didn't answer in time"
	case errors.As(err, &ae) && ae.HTTP == 429:
		return "YouTube asks to slow down: try again later"
	case errors.As(err, &ae):
		return "YouTube answered " + http.StatusText(ae.HTTP)
	case errors.Is(err, yt.ErrUnplayable):
		return "YouTube gave no stream for this song"
	}
	s := err.Error()
	if yt.Offline(err) || strings.Contains(s, "no such host") || strings.Contains(s, "network is unreachable") || strings.Contains(s, "connection refused") {
		return "No internet: check the Q2's Wi-Fi"
	}
	if len(s) > 110 {
		s = s[:110]
	}
	return s
}

func readJSON(path string, v any) bool {
	b, err := os.ReadFile(path)
	return err == nil && json.Unmarshal(b, v) == nil
}

func writeJSON(path string, v any, mode os.FileMode) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if err := q2.WriteFile(path, b); err != nil {
		return err
	}
	return os.Chmod(path, mode)
}
