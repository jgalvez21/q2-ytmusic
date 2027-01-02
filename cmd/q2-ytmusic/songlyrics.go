package main

import (
	"context"
	"errors"
	"log"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"q2-ytmusic/internal/lyrics"
	"q2-ytmusic/internal/q2"
	"q2-ytmusic/internal/yt"
)

// Lyrics on Now Playing's own lyrics page (q2-pod's docs/internals.md, "lyrics for a URL queue"): the
// app leaves each song's in /tmp/q2-ytmusic.lyrics/<n>.lrc, n its place in the queue the firmware has,
// and the firmware reads it once, as the song starts. So they are fetched ahead, for the songs after
// the one playing, when that one needs nothing (settle): the music never waits for them. Only a song
// pressed in a list, which nobody saw coming, waits a moment for them, while its sound is made ready. They come from LRCLIB, timed by the word if it has them so, else from YouTube Music itself.

const (
	lyricsAhead   = readyAhead
	lyricsBehind  = 10 // kept for Previous
	lyricsKept    = lyricsAhead + lyricsBehind + 5
	lyricsTimeout = 10 * time.Second
	lyricsPause   = 300 * time.Millisecond // between two songs', as LRCLIB asks
	lyricsAgent   = "card-app-lyrics/1.0"  // LRCLIB wants a name; this one says nothing of who listens
)

var (
	lyricsWait  = 800 * time.Millisecond  // once the song's sound is ready
	lyricsMost  = 1500 * time.Millisecond // in all
	lyricsAgain = 30 * time.Second        // after a failure
)

type songLyrics struct {
	d     *daemon
	moved chan struct{} // told with queuer.moved

	mu    sync.Mutex
	kept  map[string]lyrics.Lyrics // by videoId, those without any too
	order []string                 // kept's ids, the oldest first
	under map[string]chan struct{} // being fetched; closed once done
	rest  time.Time                // nothing is asked until then
}

func newSongLyrics(d *daemon) *songLyrics {
	return &songLyrics{d: d, moved: make(chan struct{}, 1), kept: map[string]lyrics.Lyrics{}, under: map[string]chan struct{}{}}
}

func (s settings) lyricsOn() bool { return s.Lyrics == nil || *s.Lyrics }

func (l *songLyrics) of(id string) (lyrics.Lyrics, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	t, ok := l.kept[id]
	return t, ok
}

func (l *songLyrics) resting() time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	return time.Until(l.rest)
}

// pressed fetches the lyrics of a song about to start and, to wait a little for them, its sound beside them.
func (l *songLyrics) pressed(t yt.Track, wait bool) {
	s := l.d.settings()
	if _, ok := l.of(t.ID); ok || !s.lyricsOn() || l.resting() > 0 {
		return
	}
	done := make(chan struct{})
	go func() { l.fetch(t); close(done) }()
	if !wait {
		return
	}
	sound := make(chan struct{})
	go func() {
		defer close(sound)
		ctx, cancel := context.WithTimeout(context.Background(), startTimeout)
		defer cancel()
		l.d.heads.get(ctx, t.ID, s.streamFormat(), false)
	}()
	least, most := time.After(lyricsWait), time.After(lyricsMost)
	for range 2 { // for the sound and lyricsWait, both
		select {
		case <-done:
			return
		case <-most:
			return
		case <-sound:
			sound = nil
		case <-least:
			least = nil
		}
	}
}

// fetch gets the song's lyrics and puts them where the firmware looks. False when they can't be had now.
func (l *songLyrics) fetch(t yt.Track) bool {
	l.mu.Lock()
	if _, ok := l.kept[t.ID]; ok {
		l.mu.Unlock()
		return true
	}
	if c := l.under[t.ID]; c != nil {
		l.mu.Unlock()
		<-c
		_, ok := l.of(t.ID)
		return ok
	}
	c := make(chan struct{})
	l.under[t.ID] = c
	l.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), lyricsTimeout)
	defer cancel()
	got, err := l.find(ctx, t)
	l.mu.Lock()
	delete(l.under, t.ID)
	close(c)
	if err != nil {
		rest := lyricsAgain
		var busy *lyrics.Busy
		if errors.As(err, &busy) {
			rest = max(rest, busy.After)
		}
		l.rest = time.Now().Add(rest + rand.N(rest/4))
		l.mu.Unlock()
		log.Printf("lyrics %s: %v", t.ID, err)
		return false
	}
	l.kept[t.ID] = got
	l.order = append(l.order, t.ID)
	for len(l.order) > lyricsKept {
		delete(l.kept, l.order[0])
		l.order = l.order[1:]
	}
	l.mu.Unlock()
	l.d.q.leaveLyrics(t.ID)
	return true
}

// find asks LRCLIB and, when it has none with times, YouTube Music. An error is one to try again after:
// a source that answers nonsense has no lyrics.
func (l *songLyrics) find(ctx context.Context, t yt.Track) (lyrics.Lyrics, error) {
	d := l.d
	c, _ := d.yt()
	lib := &lyrics.Client{HTTP: d.http, Base: "https://lrclib.net", Agent: lyricsAgent}
	if apiBase != "" {
		lib.Base = apiBase
	}
	got, err := lib.Find(ctx, lyrics.Song{Title: t.Title, Artist: t.Artist, Album: t.Album, Seconds: t.Seconds})
	if err == nil && (got.Kind >= lyrics.Lines || got.Instrumental) {
		return got, nil
	}
	lines, timed, yerr := c.Anonymous().Lyrics(ctx, t.ID)
	if yerr == nil {
		own := make([]lyrics.Line, len(lines))
		for i, x := range lines {
			own[i] = lyrics.Line{MS: x.MS, Text: x.Text}
		}
		if y := lyrics.FromLines(own, timed); y.Kind > got.Kind {
			return y, nil
		}
	}
	var busy *lyrics.Busy
	for _, e := range []error{err, yerr} {
		if e != nil && got.Kind == lyrics.None && (yt.Offline(e) || ctx.Err() != nil || errors.As(e, &busy)) {
			return lyrics.Lyrics{}, e
		}
	}
	return got, nil
}

// run fetches the lyrics of the songs ahead, one at a time.
func (l *songLyrics) run(stop chan struct{}) {
	for {
		select {
		case <-stop:
			return
		case <-l.moved:
		}
		l.d.q.tidyLyrics()
		for {
			if _, ok := l.next(); !ok {
				break
			}
			wait := max(l.resting(), lyricsPause)
			select {
			case <-stop:
				return
			case <-time.After(wait):
			}
			if !l.d.settle(stop) {
				return
			}
			if t, ok := l.next(); ok { // the queue may have moved on meanwhile
				l.fetch(t)
			}
		}
	}
}

// next is the first song ahead whose lyrics haven't been looked for.
func (l *songLyrics) next() (yt.Track, bool) {
	if !l.d.settings().lyricsOn() {
		return yt.Track{}, false
	}
	q := l.d.q
	q.mu.Lock()
	defer q.mu.Unlock()
	for i := q.at + 1; i <= q.at+lyricsAhead; i++ {
		t, ok := q.upcoming(i)
		if !ok {
			break
		}
		if _, had := l.of(t.ID); !had {
			return t, true
		}
	}
	return yt.Track{}, false
}

func (q *queuer) lyricsDir() string { return filepath.Join(q.d.tmp, "q2-"+appID+".lyrics") }

// leaveLyrics writes the lyrics kept for song id, or for all near the one playing with "", to their
// places in the queue the firmware has.
func (q *queuer) leaveLyrics(id string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.leave(id)
}

func (q *queuer) leave(id string) {
	if !q.d.settings().lyricsOn() {
		return
	}
	for i := max(q.lo, q.at-lyricsBehind); i < min(q.hi, q.at+lyricsAhead+1); i++ {
		if id != "" && q.all[i].ID != id {
			continue
		}
		t, ok := q.d.lyrics.of(q.all[i].ID)
		if !ok || t.Kind == lyrics.None {
			continue
		}
		p := filepath.Join(q.lyricsDir(), strconv.Itoa(i-q.lo)+".lrc")
		if exists(p) {
			continue
		}
		os.MkdirAll(q.lyricsDir(), 0o755)
		if err := q2.WriteFile(p, []byte(t.LRC)); err != nil {
			log.Printf("lyrics: %v", err)
		}
	}
}

// tidyLyrics drops the files of songs no longer near the one playing, and leaves those of songs that are.
func (q *queuer) tidyLyrics() {
	q.mu.Lock()
	defer q.mu.Unlock()
	files, _ := os.ReadDir(q.lyricsDir())
	for _, f := range files {
		n, err := strconv.Atoi(strings.TrimSuffix(f.Name(), ".lrc"))
		if i := q.lo + n; err != nil || i < q.at-lyricsBehind || i > q.at+lyricsAhead {
			os.Remove(filepath.Join(q.lyricsDir(), f.Name()))
		}
	}
	q.leave("")
}

// lyricsText says on the song's page what lyrics it has, once they were looked for.
func (d *daemon) lyricsText(id string) string {
	t, ok := d.lyrics.of(id)
	switch {
	case !ok || !d.settings().lyricsOn():
		return ""
	case t.Kind == lyrics.Words:
		return "Word by word"
	case t.Kind == lyrics.Lines:
		return "Line by line"
	case t.Kind == lyrics.Plain:
		return "Without times"
	case t.Instrumental:
		return "None: instrumental"
	}
	return "None found"
}
