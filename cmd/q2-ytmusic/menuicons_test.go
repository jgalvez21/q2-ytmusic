package main

import (
	"bytes"
	"context"
	"image/jpeg"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"q2-ytmusic/internal/q2spot"
	"q2-ytmusic/internal/yt"
)

func icon(name string) string {
	b, _ := menuIcons.ReadFile("icons/" + name + ".jpg")
	return string(b)
}

// pictured fails for a row without a cover or its icon.
func (r *rig) pictured(what string, rows []q2spot.Row) {
	r.t.Helper()
	for _, row := range rows {
		got := r.cover(row)
		if got == "" {
			r.t.Errorf("%s: %q (%s %s) has no picture", what, row.Title, row.Kind, row.URI)
		} else if row.Cover == "" && got != icon(iconOf(row)) {
			r.t.Errorf("%s: %q hasn't its own icon, %q", what, row.Title, iconOf(row))
		}
	}
}

func TestIcons(t *testing.T) {
	r := newRig(t, "urls now fav pages window art field")
	r.d.covers.get = func(_ context.Context, u string) ([]byte, error) { return []byte(u), nil }
	page := func(op string, args ...string) q2spot.Reply {
		t.Helper()
		p := r.do(op, args...)
		if len(p.Rows) == 0 {
			t.Errorf("%s: no rows: %+v", op, p)
		}
		r.pictured(op, p.Rows)
		return p
	}
	page("menu") // signed out
	page("settings")
	r.signIn()
	seen := map[string]string{}
	for _, row := range page("menu").Rows {
		if got := r.cover(row); seen[got] != "" {
			t.Errorf("%s has the icon of %s", row.Title, seen[got])
		} else {
			seen[got] = row.Title
		}
	}
	page("songs")
	page("songs", "450") // Previous page first
	page("liked")
	page("playlists")
	page("search", "something")
	page("search", "")
	page("settings")
	r.do("play", "lib 3")
	page("npsong")
	page("addto", vid(3))

	d := r.d.dl
	set := func(st func()) { d.mu.Lock(); st(); d.mu.Unlock() }
	page("downloads")
	set(func() {
		d.st.Paused = true
		d.st.Queue = []job{{Track: yt.Track{ID: vid(1), Title: "One"}}}
		d.st.Failed = []job{{Track: yt.Track{ID: vid(2), Title: "Two"}, Err: "no"}}
	})
	page("downloads")
	set(func() { d.st.Paused = false })
	page("downloads")
	set(func() { d.st.Queue, d.st.Failed = nil, nil })

	// back at the menu, whatever files the lists since have taken away
	page("menu")
	page("songs")
	page("menu")
	eventually(t, "covers never settled", settled(r.d.covers))
	files, _ := os.ReadDir(filepath.Join(r.tmp, "q2-ytmusic.art"))
	if len(files) > 600 { // a window of songs, the menu and c
		t.Errorf("%d files left in /tmp", len(files))
	}
}

// TestIconNames: each row file the app names is there, each there is right for the firmware and used.
func TestIconNames(t *testing.T) {
	used := map[string]bool{}
	src, _ := filepath.Glob("*.go")
	var code strings.Builder
	for _, f := range src {
		if !strings.HasSuffix(f, "_test.go") {
			b, _ := os.ReadFile(f)
			code.Write(b)
		}
	}
	for _, m := range []map[string]string{iconNames, kindIcons} {
		for from, name := range m {
			if icon(name) == "" {
				t.Errorf("no icon %s, for %s", name, from)
			}
			used[name] = true
		}
	}
	files, _ := menuIcons.ReadDir("icons")
	for _, f := range files {
		name := strings.TrimSuffix(f.Name(), ".jpg")
		if !used[name] && !strings.Contains(code.String(), `"`+name+`"`) {
			t.Errorf("%s is no row's icon", name)
		}
		cfg, err := jpeg.DecodeConfig(bytes.NewReader([]byte(icon(name))))
		if err != nil || cfg.Width != coverPx || cfg.Height != coverPx {
			t.Errorf("%s: %v, %d x %d", name, err, cfg.Width, cfg.Height)
		}
	}
}

// A row in two lists, with an icon of its own in each, shows the one of the list on screen.
func TestIconOfTheListShown(t *testing.T) {
	r := newRig(t, "urls pages window art")
	c := r.d.covers
	a := list("pl", "A Playlist", "", "PLx")
	b := a
	b.Title, b.Icon = "Show All", "page"
	for i := 0; i < 2; i++ {
		c.show("one", []q2spot.Row{a}, true)
		r.pictured("one", []q2spot.Row{a})
		c.show("two", []q2spot.Row{b}, true)
		r.pictured("two", []q2spot.Row{b})
		c.show("three", []q2spot.Row{act("play", "x", "", "")}, true)
	}
	c.show("two", []q2spot.Row{b}, true)
	c.show("four", []q2spot.Row{act("stop", "x", "", "")}, true) // "one" and "three" go, "two" is the one before
	r.pictured("two, still on screen", []q2spot.Row{b})
}

func TestNoIconsWithoutArt(t *testing.T) {
	r := newRig(t, "urls pages window")
	r.signIn()
	r.do("menu")
	r.do("settings")
	if _, err := os.Stat(filepath.Join(r.tmp, "q2-ytmusic.art")); err == nil {
		t.Error("files for a firmware that has no covers")
	}
}

// The folder removed under the running app: the next list has its covers and icons again.
func TestPicturesRemoved(t *testing.T) {
	r := newRig(t, "urls pages window art")
	r.d.covers.get = func(_ context.Context, u string) ([]byte, error) { return []byte(u), nil }
	r.signIn()
	r.do("songs")
	eventually(t, "covers never settled", settled(r.d.covers))
	r.do("menu")
	os.RemoveAll(filepath.Join(r.tmp, "q2-ytmusic.art"))
	r.pictured("menu", r.do("menu").Rows)
	songs := r.do("songs").Rows
	r.pictured("songs", songs)
	if got := r.cover(songs[3]); !strings.HasPrefix(got, "https://") {
		t.Errorf("a song's cover is %.40q", got)
	}
	eventually(t, "covers never settled", settled(r.d.covers)) // else they come into a folder being removed
}
