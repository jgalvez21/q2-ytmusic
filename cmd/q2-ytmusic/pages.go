package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"strconv"
	"strings"
	"time"

	"q2-ytmusic/internal/q2spot"
	"q2-ytmusic/internal/yt"
)

// The Q2's YouTube Music page over Q2SPOT/1 (q2-pod's docs/librespot.md). A list row's URI is the
// op it opens and its Context the argument. A song row is an action "play" whose Context is
// "<list key> <index>" ("inorder" is the same for Play in Order, which isn't a song: a row's URI and
// Context name its cover), and a held Play/Pause on it sends its Position, "dlone", with that Context.
// List keys: "lib" (Songs), "liked" (Liked Songs), "pl:<id>", "al:<id>" (an
// album), "ar:<id>" (a library artist's songs), "pod:<id>" (a podcast), "sh:<shelf>" (a shelf's songs, explore.go) and "q:<search>".

func info(title, sub string) q2spot.Row { return q2spot.Row{Kind: "info", Title: title, Subtitle: sub} }
func act(op, title, sub, ctx string) q2spot.Row {
	return q2spot.Row{Kind: "action", URI: op, Title: title, Subtitle: sub, Context: ctx}
}
func list(op, title, sub, ctx string) q2spot.Row {
	return q2spot.Row{Kind: "list", URI: op, Title: title, Subtitle: sub, Context: ctx}
}

var searchRow = q2spot.Row{Kind: "search", URI: "search", Title: "Search", Subtitle: "A song or an artist"}

func plural(n int, one string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %ss", n, one)
}

func ago(t time.Time) string {
	switch d := time.Since(t); {
	case t.IsZero():
		return "never"
	case d < 2*time.Minute:
		return "just now"
	case d < 2*time.Hour:
		return fmt.Sprintf("%d min ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%d h ago", int(d.Hours()))
	}
	return fmt.Sprintf("%d days ago", int(time.Since(t).Hours()/24))
}

func (d *daemon) handle(req q2spot.Request) (r q2spot.Reply) {
	defer func() {
		if p := recover(); p != nil {
			log.Printf("panic in %s: %v", req.Op, p)
			r = q2spot.Fail(q2spot.Error, "Something went wrong")
		}
	}()
	r = d.answer(req)
	d.pictures(req, r.Rows)
	return r
}

func (d *daemon) answer(req q2spot.Request) q2spot.Reply {
	switch req.Op {
	case "menu":
		return d.menu()
	case "signin":
		d.signin.start()
		return q2spot.Reply{Message: "Press again for the QR code"}
	case "stop":
		return d.stopApp()
	case "settings":
		return d.settingsPage()
	case "fmt", "compat", "premium", "lyrics", "reload", "signout":
		return d.settingsOp(req.Op)
	case "downloads":
		return d.dl.page(d.caps())
	case "dlpause", "dlresume", "dlretry", "dlclear", "dlcancel":
		return d.dl.op(req.Op)
	}
	if !d.signedIn() && req.Op != "search" && req.Op != "play" && req.Op != "inorder" && req.Op != "shuffle" && req.Op != "dlone" && req.Op != "dlall" && req.Op != "dlid" {
		return q2spot.Fail(q2spot.Login, "Sign in first")
	}
	switch req.Op {
	case "songs":
		return d.trackPage("lib", req.Arg(0))
	case "liked":
		return d.trackPage("liked", req.Arg(0))
	case "playlists":
		return d.playlistsPage()
	case "pl":
		if !yt.ValidPlaylistID(req.Arg(0)) {
			return q2spot.Fail(q2spot.Bad, "Bad request")
		}
		return d.trackPage("pl:"+req.Arg(0), req.Arg(1))
	case "albums", "artists", "subs", "podcasts":
		return d.sectionPage(req.Op, req.Arg(0))
	case "artist":
		return d.artistPage(req.Arg(0), req.Arg(1))
	case "podcast":
		if !yt.ValidPage(req.Arg(0), "") {
			return q2spot.Fail(q2spot.Bad, "Bad request")
		}
		return d.trackPage("pod:"+req.Arg(0), req.Arg(1))
	case "home":
		return d.browsePage(yt.HomeID, req.Arg(0))
	case "explore":
		return d.browsePage(yt.ExploreID, req.Arg(0))
	case "page":
		return d.browsePage(req.Arg(0), req.Arg(1))
	case "shelf":
		return d.shelfPage(req.Arg(0), req.Arg(1))
	case "album":
		if !yt.ValidPage(req.Arg(0), "") {
			return q2spot.Fail(q2spot.Bad, "Bad request")
		}
		return d.trackPage("al:"+req.Arg(0), req.Arg(1))
	case "search":
		q := strings.TrimSpace(req.Arg(0))
		if q == "" {
			return q2spot.Reply{Rows: []q2spot.Row{searchRow}}
		}
		return d.trackPage("q:"+q, req.Arg(1))
	case "play", "inorder", "shuffle":
		return d.play(req.Op, req.Arg(0))
	case "dlone", "dlall":
		return d.download(req.Op == "dlall", req.Arg(0))
	case "npsong", "song", "lib", "like", "addto", "addpl", "newpl", "save", "dlid":
		return d.songOp(req)
	}
	return q2spot.Fail(q2spot.Unsupported, "Update YouTube Music")
}

func (d *daemon) menu() q2spot.Reply {
	d.cardSignIn() // over an old sign-in too: Q2 Sync's Sign in may find the app running
	if !d.signedIn() {
		row := act("signin", "Sign In", "From a phone or computer on this Wi-Fi", "")
		if d.signin.active() {
			row = q2spot.Row{Kind: "remote", URI: "signin", Title: "Sign In", Subtitle: "Scan the code with your phone"}
		} else if msg := d.signin.result(); msg != "" {
			row.Subtitle = msg
		}
		return q2spot.Reply{Message: "refresh", Rows: []q2spot.Row{row,
			info("Or copy cookies.txt to the card's", ".ytmusic folder and open this page again"),
			searchRow, list("settings", "Settings", "", "")}}
	}
	lib := d.library()
	d.mu.Lock()
	loading, n, onLiked, lerr, refused := d.loading, d.loadN, d.loadLiked, d.loadErr, d.refused
	d.mu.Unlock()
	all := lib.Songs // the library alone: Liked Songs has a page and a shuffle of its own
	shuffleSub := plural(len(all), "song")
	switch {
	case loading && len(all) == 0 && onLiked:
		shuffleSub = fmt.Sprintf("Loading Liked Songs… %d", n)
	case loading && len(all) == 0:
		shuffleSub = fmt.Sprintf("Loading your library… %d", n)
	case lerr != "" && len(all) == 0:
		shuffleSub = lerr
	}
	// Search second: as the first row, the firmware shows it only as a small glass in the title bar
	rows := []q2spot.Row{act("shuffle", "Shuffle My Library", shuffleSub, "lib 0"),
		searchRow,
		list("home", "Home", "Picked for you", ""),
		list("explore", "Explore", "New releases, charts, moods & genres", ""),
		list("songs", "Songs", plural(len(lib.Songs), "song"), ""),
		list("liked", "Liked Songs", plural(len(lib.Liked), "song"), ""),
		list("playlists", "Playlists", "", ""),
		list("albums", "Albums", d.sectionCount("albums", "album"), ""),
		list("artists", "Artists", d.sectionCount("artists", "artist"), ""),
		list("subs", "Subscriptions", "Artists you follow", ""),
		list("podcasts", "Podcasts", d.sectionCount("podcasts", "podcast"), ""),
		list("downloads", "Downloads", d.dl.summary(), ""),
		list("settings", "Settings", "", "")}
	again, message := d.signInAgain(refused)
	if loading {
		if onLiked {
			rows[5].Subtitle = fmt.Sprintf("Updating… %d", n)
		} else {
			rows[4].Subtitle = fmt.Sprintf("Updating… %d", n)
			if lib.At.IsZero() && len(lib.Liked) == 0 {
				rows[5].Subtitle = "After Songs"
			}
		}
		return q2spot.Reply{Message: "refresh", Rows: append(again, rows...)}
	}
	if lerr != "" && !refused {
		rows[len(rows)-1].Subtitle = lerr
	}
	return q2spot.Reply{Message: message, Rows: append(again, rows...)}
}

// signInAgain is the row over the menu while YouTube refuses the sign-in, and the reply's message.
func (d *daemon) signInAgain(refused bool) ([]q2spot.Row, string) {
	if !refused {
		d.signin.stop()
		return nil, ""
	}
	if d.signin.active() {
		return []q2spot.Row{{Kind: "remote", URI: "signin", Title: "Sign In Again", Subtitle: "Scan the code with your phone"}}, "refresh"
	}
	why := d.signin.result()
	if why == "" {
		why = "YouTube refused this Q2's sign-in"
	}
	return []q2spot.Row{act("signin", "Sign In Again", why, "")}, ""
}

// cardSignIn takes a cookies.txt (or a pasted Cookie header in it) copied to the app's folder.
func (d *daemon) cardSignIn() {
	p := d.path("cookies.txt")
	b, err := os.ReadFile(p)
	if err != nil {
		return
	}
	d.mu.Lock()
	wait := time.Since(d.cardTry) < cardRetry // the menu asks every 2 s
	d.mu.Unlock()
	if wait {
		return
	}
	cookie, err := yt.NormalizeCookie(string(b))
	if err != nil {
		d.signin.fail("cookies.txt: " + err.Error())
		os.Remove(p)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if name, err := d.trySignIn(ctx, auth{Cookie: cookie, AuthUser: "0"}); err != nil {
		if !errors.Is(err, yt.ErrSignedOut) { // no Wi-Fi yet, say: the cookies may be good, so they stay
			d.mu.Lock()
			first := d.cardTry.IsZero()
			d.cardTry = time.Now()
			d.mu.Unlock()
			if first {
				d.cardLog("the new sign-in in cookies.txt can't be checked yet: %s", plain(err))
			}
			d.signin.fail("Trying again soon: " + errText(err))
			return
		}
		d.signin.fail("cookies.txt: " + errText(err))
		d.cardLog("YouTube refused the new sign-in in cookies.txt: %s; %s", plain(err), yt.CookieNames(cookie))
	} else {
		d.signin.fail("")
		log.Printf("signed in from cookies.txt as %s", name)
	}
	os.Remove(p) // the cookies are in auth.json now, or no good
}

// trySignIn checks a sign-in with YouTube and saves it; the account's name on success.
func (d *daemon) trySignIn(ctx context.Context, a auth) (string, error) {
	c := d.newClient(a)
	name, err := c.Account(ctx)
	if err != nil {
		return "", err
	}
	a.Account, a.Cookie, a.At = name, c.Cookie(), time.Now()
	if err := d.setAuth(a); err != nil {
		return "", err
	}
	d.cardLog("signed in: %s", yt.CookieNames(a.Cookie))
	d.reloadLibrary()
	return name, nil
}

// tracks is a list's songs and title: the library's from the cache, a playlist's or a search's
// fetched (and kept listTTL).
func (d *daemon) tracks(key string) (string, []yt.Track, error) {
	lib := d.library()
	switch key {
	case "lib":
		return "Songs", lib.Songs, nil
	case "liked":
		return "Liked Songs", lib.Liked, nil
	}
	if strings.HasPrefix(key, "sh:") {
		return d.shelfTracks(key[3:])
	}
	d.mu.Lock()
	if l, ok := d.lists[key]; ok && time.Since(l.at) < listTTL {
		d.mu.Unlock()
		return l.title, l.tracks, nil
	}
	c := d.client
	d.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 14*time.Second)
	defer cancel()
	var title string
	var t []yt.Track
	var err error
	switch {
	case strings.HasPrefix(key, "pl:"):
		id := key[3:]
		title = d.playlistTitle(id)
		t, err = c.PlaylistTracks(ctx, id, 5000, nil)
		if errors.Is(err, yt.ErrSignedOut) { // a public one opens without the sign-in
			if pub, perr := c.Anonymous().PlaylistTracks(ctx, id, 5000, nil); perr == nil && len(pub) > 0 {
				t, err = pub, nil
			}
		}
	case strings.HasPrefix(key, "al:"):
		title, t, err = c.AlbumTracks(ctx, key[3:])
		if errors.Is(err, yt.ErrSignedOut) {
			title, t, err = c.Anonymous().AlbumTracks(ctx, key[3:])
		}
	case strings.HasPrefix(key, "ar:"):
		title = d.nameOf(key[3:], "Artist")
		t, err = c.ArtistTracks(ctx, key[3:])
	case strings.HasPrefix(key, "pod:"):
		title = d.nameOf(key[4:], "Podcast")
		t, err = c.PodcastTracks(ctx, key[4:])
		for i := range t { // the rows don't say whose they are
			if t[i].Artist == "" {
				t[i].Artist = title
			}
		}
	case strings.HasPrefix(key, "q:"):
		title = key[2:]
		t, err = c.Search(ctx, key[2:])
	default:
		return "", nil, fmt.Errorf("no list %q", key)
	}
	if err != nil {
		d.noteErr(c, err)
		return title, nil, err
	}
	d.mu.Lock()
	d.keepList(key, &cachedList{title: title, tracks: t, at: time.Now()})
	d.mu.Unlock()
	return title, t, nil
}

func (d *daemon) playlistTitle(id string) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	if l, ok := d.lists["playlists"]; ok {
		for _, t := range l.tracks {
			if t.ID == id {
				return t.Title
			}
		}
	}
	if id == "LM" {
		return "Liked Music"
	}
	if t := d.names[id]; t != "" {
		return t
	}
	return "Playlist"
}

// playlists is the library's playlists (kept as tracks: id, title and subtitle are all the pages
// need), fetched again after listTTL or once a playlist was made.
func (d *daemon) playlists() ([]yt.Track, error) {
	d.mu.Lock()
	l, ok := d.lists["playlists"]
	c := d.client
	d.mu.Unlock()
	if ok && time.Since(l.at) < listTTL {
		return l.tracks, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 14*time.Second)
	defer cancel()
	pls, err := c.Playlists(ctx)
	if err != nil {
		d.noteErr(c, err)
		return nil, err
	}
	d.taken(c)
	l = &cachedList{at: time.Now()}
	for _, p := range pls {
		l.tracks = append(l.tracks, yt.Track{ID: p.ID, Title: p.Title, Artist: p.Subtitle})
	}
	d.mu.Lock()
	d.lists["playlists"] = l
	d.mu.Unlock()
	return l.tracks, nil
}

func (d *daemon) playlistsPage() q2spot.Reply {
	pls, err := d.playlists()
	if err != nil {
		return q2spot.Fail(q2spot.Error, errText(err))
	}
	var rows []q2spot.Row
	if d.caps().Field {
		rows = append(rows, q2spot.Row{Kind: "field", URI: "newpl", Title: "New Playlist", Subtitle: "Type its name"})
	}
	if len(pls) == 0 {
		rows = append(rows, info("No playlists yet", "Make one here or in YouTube Music"))
	}
	for _, p := range pls {
		rows = append(rows, list("pl", p.Title, p.Artist, p.ID))
	}
	return q2spot.Reply{Rows: rows}
}

func subtitle(t yt.Track) string {
	parts := []string{}
	for _, s := range []string{t.Artist, t.Album} {
		if s != "" {
			parts = append(parts, s)
		}
	}
	return strings.Join(parts, " · ")
}

// trackPage is a list's songs from cursor (a row offset) on, its Shuffle, Play and Download rows
// first on the first page.
func (d *daemon) trackPage(key, cursor string) q2spot.Reply {
	_, tracks, err := d.tracks(key)
	if err != nil {
		if cursor != "" {
			return q2spot.Fail(q2spot.Error, errText(err))
		}
		return q2spot.Reply{Rows: []q2spot.Row{info("Couldn't load this list", errText(err))}}
	}
	if len(tracks) == 0 {
		d.mu.Lock()
		loading := d.loading
		d.mu.Unlock()
		if loading && (key == "lib" || key == "liked") {
			return q2spot.Reply{Message: "refresh", Rows: []q2spot.Row{info("Loading your library…", "")}}
		}
		if strings.HasPrefix(key, "q:") {
			return q2spot.Reply{Rows: []q2spot.Row{searchRow, info("No songs found", "")}}
		}
		return q2spot.Reply{Rows: []q2spot.Row{info("No songs here", "")}}
	}
	// a held Play/Pause downloads a song of the library's lists, and saves a found one to the library
	hold := "dlone"
	if strings.HasPrefix(key, "q:") {
		hold = "save"
	}
	var mine map[string]bool
	if hold == "save" {
		mine = d.librarySet()
	}
	rows := make([]q2spot.Row, len(tracks))
	for i, t := range tracks {
		rows[i] = songRow(key, i, t, hold, mine)
	}
	var lead []q2spot.Row
	if strings.HasPrefix(key, "q:") {
		lead = append(lead, info("Hold Play/Pause on a song", "to add it to your library"), searchRow)
	} else {
		lead = append(lead, act("shuffle", "Shuffle", plural(len(tracks), "song"), key+" 0"))
	}
	if id, ok := strings.CutPrefix(key, "ar:"); ok {
		page := list("page", "Artist's Page", "Albums, top songs and more", strings.TrimPrefix(id, "MPLA"))
		page.Icon = "artists"
		lead = append(lead, page)
	}
	lead = append(lead, act("inorder", "Play in Order", "", key+" 0"))
	if !strings.HasPrefix(key, "q:") {
		lead = append(lead, act("dlall", "Download All", "To the card, for playing offline", key+" 0"))
	}
	return d.paged(lead, rows, cursor)
}

// Long lists: on Q2 Pod with "window" a window of winRows rows at a time (the firmware fetches its
// pages itself), else pages with More…. The lead rows are only on the list's first page.
const (
	winReply = 45
	winRows  = 10 * winReply
)

func (d *daemon) paged(lead, rows []q2spot.Row, cursor string) q2spot.Reply {
	c := d.caps()
	off, _ := strconv.Atoi(cursor)
	off = max(0, min(off, len(rows)))
	var r q2spot.Reply
	if off == 0 {
		r.Rows = append(r.Rows, lead...)
	}
	if c.Window && off > 0 && off%winRows == 0 {
		prev := ""
		if off > winRows {
			prev = strconv.Itoa(off - winRows)
		}
		r.Rows = append(r.Rows, q2spot.Row{Kind: "page", URI: "prev", Title: "Previous page", Context: prev})
	}
	room := q2spot.MaxRows - len(r.Rows) - 1
	if c.Window {
		room = min(room, winRows-off%winRows)
	}
	end := min(off+room, len(rows))
	r.Rows = append(r.Rows, rows[off:end]...)
	if n := fit(r.Rows); n < len(r.Rows) {
		end -= len(r.Rows) - n
		r.Rows = r.Rows[:n]
	}
	if end < len(rows) {
		if c.Window && end%winRows == 0 {
			r.Rows = append(r.Rows, q2spot.Row{Kind: "page", URI: "next", Title: "Next page", Context: strconv.Itoa(end)})
		} else {
			r.Cursor = strconv.Itoa(end)
		}
	}
	if c.Pages && r.Cursor != "" {
		r.Message = "pages"
	}
	return r
}

// fit is how many of rows one reply carries in 64 KiB.
func fit(rows []q2spot.Row) int {
	r := q2spot.Reply{Message: strings.Repeat("x", q2spot.MaxMessage), Cursor: "9999999999", Rows: rows}
	_, kept := r.Encode("99999999999999999999")
	return max(kept, 1)
}

// listArg splits "<key> <index>": the index is after the last space, as a search's key may hold
// spaces (and end in a number).
func listArg(arg string) (key string, i int, ok bool) {
	j := strings.LastIndexByte(arg, ' ')
	if j <= 0 {
		return "", 0, false
	}
	v, err := strconv.Atoi(arg[j+1:])
	if err != nil || v < 0 {
		return "", 0, false
	}
	return arg[:j], v, true
}

func (d *daemon) play(op, arg string) q2spot.Reply {
	shuffle := op == "shuffle"
	key, i, ok := listArg(arg)
	if !ok {
		return q2spot.Fail(q2spot.Bad, "Bad request")
	}
	if !d.caps().URLs {
		return q2spot.Fail(q2spot.Unsupported, "Needs Q2 Pod 1.7.3 or later")
	}
	_, tracks, err := d.tracks(key)
	if err != nil {
		return q2spot.Fail(q2spot.Error, errText(err))
	}
	if len(tracks) == 0 {
		return q2spot.Fail(q2spot.Unavailable, "Nothing to play")
	}
	if shuffle {
		tracks = shuffled(tracks)
		i = 0
	}
	if i >= len(tracks) {
		return q2spot.Fail(q2spot.Unavailable, "Nothing to play")
	}
	d.lyrics.pressed(tracks[i], op == "play") // the others ask for no song of their own
	if err := d.q.start(tracks, i, shuffle); err != nil {
		return q2spot.Fail(q2spot.Error, errText(err))
	}
	if shuffle {
		if d.caps().Now {
			return q2spot.Reply{Message: "Shuffling " + plural(len(tracks), "song") + ", on repeat"}
		}
		return q2spot.Reply{Message: "Shuffling " + plural(len(tracks), "song")}
	}
	return q2spot.Reply{Message: "Playing " + q2spot.Cut(tracks[i].Title, 100)}
}

func (d *daemon) download(all bool, arg string) q2spot.Reply {
	key, i, ok := listArg(arg)
	if !ok {
		return q2spot.Fail(q2spot.Bad, "Bad request")
	}
	title, tracks, err := d.tracks(key)
	if err != nil {
		return q2spot.Fail(q2spot.Error, errText(err))
	}
	if !all {
		if i >= len(tracks) {
			return q2spot.Fail(q2spot.Unavailable, "Nothing to download")
		}
		n := d.dl.add([]yt.Track{tracks[i]}, "")
		if n == 0 {
			return q2spot.Reply{Message: "Already on the card"}
		}
		return q2spot.Reply{Message: "Downloading " + q2spot.Cut(tracks[i].Title, 90)}
	}
	playlist := ""
	if strings.HasPrefix(key, "pl:") || key == "liked" {
		playlist = title
	}
	n := d.dl.add(tracks, playlist)
	if n == 0 {
		return q2spot.Reply{Message: "All on the card already"}
	}
	return q2spot.Reply{Message: "Downloading " + plural(n, "song")}
}

func (d *daemon) settingsPage() q2spot.Reply {
	s := d.settings()
	d.mu.Lock()
	a, lib := d.au, d.lib
	d.mu.Unlock()
	format := "AAC (m4a)"
	if s.Format == "opus" {
		format = "Opus (WebM)"
	}
	compat := "Off"
	if s.Compat {
		compat = "On: AAC through the Q2's ffmpeg, no seeking"
	}
	words := "Off"
	if s.lyricsOn() {
		words = "On Now Playing, word by word if found so"
	}
	rows := []q2spot.Row{act("premium", "Premium Audio", d.prem.status(), ""),
		act("fmt", "Stream Format", format, ""), act("compat", "Compatibility Mode", compat, ""),
		act("lyrics", "Lyrics", words, "")}
	if a.Cookie != "" {
		rows = append(rows, act("reload", "Refresh Library", plural(len(lib.Songs), "song")+" · "+ago(lib.At), ""),
			act("signout", "Sign Out", a.Account, ""))
	}
	rows = append(rows, act("stop", "Stop YouTube Music", "Pauses its music and frees its memory", ""),
		info("Version", version))
	return q2spot.Reply{Rows: rows}
}

func (d *daemon) settingsOp(op string) q2spot.Reply {
	s := d.settings()
	switch op {
	case "fmt":
		if s.Format == "opus" {
			s.Format = "m4a"
		} else {
			s.Format = "opus"
		}
		d.saveSettings(s)
		return q2spot.Reply{Message: "Applies to the next songs you play"}
	case "premium":
		on := !s.premiumOn()
		s.Premium = &on
		d.saveSettings(s)
		if !on {
			d.prem.stop()
			return q2spot.Reply{Message: "Premium Audio off: 128 kbps from the next song"}
		}
		return q2spot.Reply{Message: "Premium Audio on: 256 kbps from the next song"}
	case "lyrics":
		on := !s.lyricsOn()
		s.Lyrics = &on
		d.saveSettings(s)
		if !on {
			return q2spot.Reply{Message: "Lyrics off from the next songs you play"}
		}
		return q2spot.Reply{Message: "Lyrics on from the next songs you play"}
	case "compat":
		s.Compat = !s.Compat
		d.saveSettings(s)
		return q2spot.Reply{Message: "Applies to the next songs you play"}
	case "reload":
		if !d.signedIn() {
			return q2spot.Fail(q2spot.Login, "Sign in first")
		}
		d.forgetSections()
		d.reloadLibrary()
		return q2spot.Reply{Message: "Refreshing your library"}
	case "signout":
		d.mu.Lock()
		second := time.Since(d.signout) < 5*time.Second
		d.signout = time.Now()
		d.mu.Unlock()
		if !second {
			return q2spot.Reply{Message: "Press again to sign out"}
		}
		d.setAuth(auth{})
		return q2spot.Reply{Message: "Signed out"}
	}
	return q2spot.Reply{}
}
