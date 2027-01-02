package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"q2-ytmusic/internal/q2spot"
)

// lyricsSite stands in for LRCLIB before the rig's YouTube: each song's lyrics are its own title.
type lyricsSite struct {
	mu    sync.Mutex
	asked []string
	delay atomic.Int64
	down  atomic.Bool
}

func (s *lyricsSite) count() int { s.mu.Lock(); defer s.mu.Unlock(); return len(s.asked) }

func lyricsRig(t *testing.T) (*rig, *lyricsSite) {
	r := newRig(t, "urls now")
	site := &lyricsSite{}
	tube, _ := url.Parse(apiBase)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		switch {
		case q.Header.Get("X-Goog-FieldMask") != "":
			fmt.Fprint(w, `{}`) // YouTube Music has none
		case strings.HasPrefix(q.URL.Path, "/api/"):
			time.Sleep(time.Duration(site.delay.Load()))
			if site.down.Load() {
				w.WriteHeader(503)
				return
			}
			if title := q.URL.Query().Get("track_name"); title != "" {
				site.mu.Lock()
				site.asked = append(site.asked, title)
				site.mu.Unlock()
				n := strings.Fields(title)[2] // "Song number <n> with…"
				i, _ := strconv.Atoi(n)
				fmt.Fprintf(w, `[{"id":%d,"trackName":%q,"artistName":"Artist %d","duration":200,"hasSyncedLyrics":true}]`, i+1, title, i%40)
				return
			}
			n, _ := strconv.Atoi(strings.TrimPrefix(q.URL.Path, "/api/get/"))
			fmt.Fprintf(w, `{"syncedLyrics":"[00:01.00]%s"}`, vid(n-1))
		default:
			httputil.NewSingleHostReverseProxy(tube).ServeHTTP(w, q)
		}
	}))
	t.Cleanup(srv.Close)
	apiBase = srv.URL
	r.d.http = srv.Client()
	r.d.rebuildClient()
	r.signIn()
	stop, stopped := make(chan struct{}), make(chan struct{})
	go func() { r.d.lyrics.run(stop); close(stopped) }()
	t.Cleanup(func() { close(stop); <-stopped })
	return r, site
}

func (r *rig) lyric(n int) string {
	b, _ := os.ReadFile(filepath.Join(r.tmp, "q2-ytmusic.lyrics", strconv.Itoa(n)+".lrc"))
	return string(b)
}

// Each song's lyrics are at its place in the firmware's queue before it plays, and only near it.
func TestLyricsAhead(t *testing.T) {
	r, site := lyricsRig(t)
	if rep := r.do("play", "lib 100"); rep.Status != "" && rep.Status != q2spot.OK {
		t.Fatalf("%+v", rep)
	}
	_, start, ids, _ := readQueue(t, r.tmp)
	if got := r.lyric(start); got != "[00:01.00]"+ids[start] {
		t.Fatalf("the song pressed has %q as it starts", got)
	}
	ready := func(at int) func() bool {
		return func() bool { return r.lyric(at+lyricsAhead) == "[00:01.00]"+ids[at+lyricsAhead] }
	}
	eventually(t, "the lyrics ahead", ready(start))
	r.d.q.asked(ids[start+3])
	eventually(t, "those after a skip", ready(start+3))
	time.Sleep(lyricsPause + 100*time.Millisecond)
	if n := site.count(); n != 1+lyricsAhead+3 {
		t.Errorf("%d songs looked for", n)
	}
	r.d.q.asked(ids[start+30])
	eventually(t, "those after a jump", ready(start+30))
	if r.lyric(start) != "" {
		t.Error("lyrics left of a song long gone")
	}
	if p := r.do("npsong"); len(p.Rows) == 0 {
		t.Error("no song page")
	}
	r.do("play", "lib 7") // another queue: none of the last one's
	_, start, ids, _ = readQueue(t, r.tmp)
	files, _ := os.ReadDir(filepath.Join(r.tmp, "q2-ytmusic.lyrics"))
	for _, f := range files {
		n, _ := strconv.Atoi(strings.TrimSuffix(f.Name(), ".lrc"))
		if got := r.lyric(n); got != "[00:01.00]"+ids[n] {
			t.Errorf("song %d has %q", n, got)
		}
	}
}

// A slow, failing or unwanted source of lyrics never holds the music up.
func TestLyricsDontWait(t *testing.T) {
	r, site := lyricsRig(t)
	site.delay.Store(int64(1500 * time.Millisecond))
	began := time.Now()
	r.do("play", "lib 100")
	if took := time.Since(began); took > lyricsWait+400*time.Millisecond {
		t.Errorf("a slow site held the start up %v", took)
	}
	began = time.Now()
	r.do("shuffle", "lib 0")
	if took := time.Since(began); took > 300*time.Millisecond {
		t.Errorf("a shuffle waited %v", took)
	}
	eventually(t, "the slow ones", func() bool { return site.count() >= 2 })
	site.delay.Store(0)
	site.down.Store(true)
	eventually(t, "a rest", func() bool {
		r.d.q.asked(r.d.q.all[r.d.q.at+1].ID)
		return r.d.lyrics.resting() > 0
	})
	began = time.Now()
	r.do("play", "lib 500")
	if took := time.Since(began); took > 300*time.Millisecond {
		t.Errorf("with the site down the start took %v", took)
	}
	r.do("lyrics")
	r.d.lyrics.mu.Lock()
	r.d.lyrics.rest = time.Time{}
	r.d.lyrics.mu.Unlock()
	n := site.count()
	r.do("play", "lib 900")
	time.Sleep(500 * time.Millisecond)
	if site.count() != n {
		t.Error("asked for with Lyrics off")
	}
}
