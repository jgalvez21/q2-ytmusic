package main

import (
	"context"
	"strings"
	"testing"
	"time"

	"q2-ytmusic/internal/q2spot"
	"q2-ytmusic/internal/yt"
)

func row(t *testing.T, r q2spot.Reply, title string) q2spot.Row {
	t.Helper()
	for _, x := range r.Rows {
		if x.Title == title {
			return x
		}
	}
	t.Fatalf("no row %q in %+v", title, r)
	return q2spot.Row{}
}

// open presses a list row, as the firmware does.
func (r *rig) open(x q2spot.Row) q2spot.Reply {
	if x.Kind != "list" {
		r.t.Fatalf("%q is %s", x.Title, x.Kind)
	}
	args := []string{x.Context}
	if x.Context == "" {
		args = nil
	}
	p := r.do(x.URI, args...)
	if r.d.caps().Art {
		r.pictured(x.Title, p.Rows)
	}
	return p
}

func TestHomeAndExplore(t *testing.T) {
	gotFeedback = nil
	r := newRig(t, "urls now fav pages window art field")
	r.d.covers.get = func(_ context.Context, u string) ([]byte, error) { return []byte(u), nil }
	r.signIn()
	menu := r.do("menu")
	home := r.open(row(t, menu, "Home"))
	picks := r.open(row(t, home, "Quick picks | 100%"))
	if picks.Rows[0].URI != "shuffle" || picks.Rows[1].URI != "inorder" || len(picks.Rows) != 32 {
		t.Fatalf("quick picks: %d rows %+v", len(picks.Rows), picks.Rows[:3])
	}
	// the third song starts the shelf's songs at it
	r.do(picks.Rows[4].URI, picks.Rows[4].Context)
	if _, start, ids, _ := readQueue(t, r.tmp); start != 2 || len(ids) != 30 || ids[2] != vid(8002) {
		t.Fatalf("queue from %d: %v", start, ids)
	}
	if rep := r.do(picks.Rows[0].URI, picks.Rows[0].Context); !strings.Contains(rep.Message, "Shuffling 30 songs") {
		t.Errorf("shuffle %+v", rep)
	}
	if picks.Rows[4].Position != "save" {
		t.Errorf("held: %q", picks.Rows[4].Position)
	}
	// a shelf of both: the song's place is counted among the songs
	mixed := r.open(row(t, home, "Listen again"))
	if s := mixed.Rows[2]; s.Context != "sh:FEmusic_home||Listen again 0" {
		t.Errorf("song after an album and a playlist: %+v", s)
	}
	album := r.open(row(t, mixed, "An Album"))
	if s := album.Rows[3]; s.Title == "" || s.Context != "al:MPREb_a 0" || s.Position != "dlone" {
		t.Errorf("album %+v", album.Rows)
	}
	r.open(row(t, mixed, "A Mix"))
	if got := r.d.playlistTitle("RDTMAKmix"); got != "A Mix" {
		t.Errorf("playlist called %q", got)
	}

	ex := r.open(row(t, menu, "Explore"))
	if ex.Rows[0].Title != "Charts" || ex.Rows[0].Context != "FEmusic_charts|ab%3D" {
		t.Fatalf("explore %+v", ex.Rows)
	}
	for _, x := range ex.Rows[1:] {
		if x.Title == "Charts again" {
			t.Error("a page linked and shown both")
		}
	}
	charts := r.open(ex.Rows[0]) // its only shelf, opened out
	if charts.Rows[0].Title != "Top 100" || charts.Rows[0].URI != "pl" {
		t.Errorf("charts %+v", charts.Rows)
	}

	// Home fetched anew without the shelf: said, not another shelf's songs
	r.d.mu.Lock()
	r.d.pages[yt.HomeID+"|"] = &cachedPage{shelves: []yt.Shelf{{Title: "Other"}}, at: time.Now()}
	r.d.mu.Unlock()
	if rep := r.do("shelf", "FEmusic_home||Listen again"); rep.Status != q2spot.Error || !strings.Contains(rep.Message, "changed") {
		t.Errorf("gone shelf %+v", rep)
	}
	for _, bad := range []string{"", "../x", "FEmusic_home|a b"} {
		if rep := r.do("page", bad); rep.Status != q2spot.Bad {
			t.Errorf("page %q: %+v", bad, rep)
		}
	}
	r.d.setAuth(auth{})
	if r.d.pages != nil {
		t.Error("Home kept after Sign Out")
	}
}
