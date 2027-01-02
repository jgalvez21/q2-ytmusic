package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"q2-ytmusic/internal/yt"
)

// refusing is a YouTube that no longer takes the cookies: 401, or 200 as signed out.
func refusing(t *testing.T, status int) string {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		w.Write([]byte(`{"responseContext":{"serviceTrackingParams":[{"params":[{"key":"logged_in","value":"0"}]}]}}`))
	}))
	t.Cleanup(s.Close)
	return s.URL
}

// Cookies YouTube stops taking: the menu offers Sign In Again, the card's log says why, and a new
// cookies.txt is taken though the app is still signed in with the old ones.
func TestSignInRefused(t *testing.T) {
	for _, status := range []int{401, 200} {
		r := newRig(t, "urls pages art")
		withSections(t, map[string]func(string) map[string]any{
			yt.LibAlbums: always(func() map[string]any { return grid("", ytTwoRow("An Album", "MPREb_a", "")) })})
		r.signIn()
		if m := r.do("menu"); m.Rows[0].Title != "Shuffle My Library" {
			t.Fatalf("menu %+v", m.Rows[0])
		}
		good := apiBase
		use := func(base string) {
			apiBase = base
			r.d.mu.Lock()
			r.d.rebuildClient()
			r.d.mu.Unlock()
		}
		use(refusing(t, status))
		for _, op := range []string{"playlists", "albums", "artists"} {
			r.do(op)
			r.d.loads.Wait()
		}
		m := r.do("menu")
		if m.Rows[0].Title != "Sign In Again" || m.Rows[0].URI != "signin" || m.Rows[1].Title != "Shuffle My Library" {
			t.Fatalf("%d: menu %+v", status, m.Rows[:2])
		}
		if r.cover(m.Rows[0]) == "" || r.cover(m.Rows[1]) == "" {
			t.Errorf("%d: no icon", status)
		}
		if row(t, m, "Songs").Subtitle != "3200 songs" {
			t.Error("the library went with the sign-in")
		}
		b, _ := os.ReadFile(filepath.Join(r.dir, "log.txt"))
		if n := strings.Count(string(b), "refused the sign-in"); n != 1 {
			t.Errorf("%d: logged %d times: %s", status, n, b)
		}
		if !strings.Contains(string(b), "no song asked for got 256 kbps") || status == 401 && !strings.Contains(string(b), "401") {
			t.Errorf("%d: what the log tells: %s", status, b)
		}
		r.d.still256("abc") // a song that still gets 256 kbps is told once
		r.d.still256("def")
		if b, _ = os.ReadFile(filepath.Join(r.dir, "log.txt")); strings.Count(string(b), "256 kbps though") != 1 {
			t.Errorf("%d: still 256: %s", status, b)
		}
		// the QR page opens over the old sign-in, and closes with it
		r.do("signin")
		if m = r.do("menu"); m.Rows[0].Kind != "remote" || m.Message != "refresh" {
			t.Errorf("QR page %+v", m.Rows[0])
		}

		p := filepath.Join(r.dir, "cookies.txt")
		os.WriteFile(p, []byte("SAPISID=old; SID=z"), 0o644) // refused too: said, and the old one stays
		r.do("menu")
		if _, err := os.Stat(p); err == nil || !r.d.signedIn() || r.d.signin.result() == "" {
			t.Error("a refused cookies.txt")
		}
		use(good)
		r.d.mu.Lock()
		r.d.cardTry = time.Time{}
		r.d.mu.Unlock()
		os.WriteFile(p, []byte("SAPISID=new; SID=z"), 0o644)
		m = r.do("menu")
		r.d.loads.Wait()
		if m.Rows[0].Title != "Shuffle My Library" || !strings.Contains(r.d.au.Cookie, "SAPISID=new") || r.d.signin.active() {
			t.Errorf("%d: after a new sign-in %+v", status, m.Rows[0])
		}
		row(t, r.do("albums"), "An Album")
	}
}

// One that was only passing goes from the menu once YouTube takes the sign-in again.
func TestSignInRefusedOnce(t *testing.T) {
	r := newRig(t, "urls pages")
	r.signIn()
	r.d.noteErr(yt.ErrSignedOut)
	if r.do("menu").Rows[0].Title != "Sign In Again" {
		t.Fatal("not said")
	}
	r.do("playlists")
	if r.do("menu").Rows[0].Title != "Shuffle My Library" {
		t.Error("still said")
	}
}
