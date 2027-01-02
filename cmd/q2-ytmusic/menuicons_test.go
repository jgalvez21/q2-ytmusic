package main

import (
	"bytes"
	"context"
	"image/jpeg"
	"os"
	"path/filepath"
	"testing"
)

func TestMenuIcons(t *testing.T) {
	r := newRig(t, "urls now fav pages window art")
	r.d.covers.get = func(_ context.Context, u string) ([]byte, error) { return []byte(u), nil }
	for _, row := range r.do("menu").Rows {
		if r.cover(row) != "" {
			t.Errorf("signed out, %s has an icon", row.Title)
		}
	}
	r.signIn()
	menu := r.do("menu").Rows
	seen := map[string]string{}
	for _, row := range menu {
		got := r.cover(row)
		cfg, err := jpeg.DecodeConfig(bytes.NewReader([]byte(got)))
		if err != nil || cfg.Width != coverPx || cfg.Height != coverPx {
			t.Errorf("%s: %v, %d x %d", row.Title, err, cfg.Width, cfg.Height)
		}
		if seen[got] != "" {
			t.Errorf("%s has the icon of %s", row.Title, seen[got])
		}
		seen[got] = row.Title
	}
	files, _ := menuIcons.ReadDir("icons")
	if len(files) != len(menu)+1 { // and Sign In Again: refused_test.go
		t.Errorf("%d icons for %d rows", len(files), len(menu))
	}
	// no row of the pages below takes one of the menu's icons, and they stay while lists come and go
	for _, op := range [][]string{{"songs"}, {"liked"}, {"playlists"}, {"downloads"}, {"settings"}, {"search", "something"}, {"search", ""}} {
		for _, row := range r.do(op[0], op[1:]...).Rows {
			if seen[r.cover(row)] != "" {
				t.Errorf("%s: %s has the icon of %s", op[0], row.Title, seen[r.cover(row)])
			}
		}
	}
	for _, row := range menu {
		if seen[r.cover(row)] != row.Title {
			t.Errorf("%s lost its icon", row.Title)
		}
	}
	if rep := r.do("shuffle", menu[0].Context); rep.Status != "" && rep.Status != "ok" {
		t.Errorf("Shuffle My Library: %+v", rep)
	}
	r.do("signout")
	r.do("signout")
	for _, row := range r.do("menu").Rows {
		if r.cover(row) != "" {
			t.Errorf("signed out again, %s has an icon", row.Title)
		}
	}
}

func TestNoMenuIconsWithoutArt(t *testing.T) {
	r := newRig(t, "urls pages window")
	r.signIn()
	r.do("menu")
	if _, err := os.Stat(filepath.Join(r.tmp, "q2-ytmusic.art")); err == nil {
		t.Error("files for a firmware that has no covers")
	}
}
