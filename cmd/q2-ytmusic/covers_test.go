package main

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"q2-ytmusic/internal/q2spot"
	"q2-ytmusic/internal/yt"
)

func (r *rig) cover(row q2spot.Row) string {
	b, _ := os.ReadFile(filepath.Join(r.tmp, "q2-ytmusic.art", rowFile(row)))
	return string(b)
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for i := 0; i < 300; i++ {
		if ok() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal(what)
}

func settled(c *covers) func() bool {
	return func() bool { c.mu.Lock(); defer c.mu.Unlock(); return c.workers == 0 && len(c.jobs) == 0 }
}

// The key as the firmware's test computes it (q2-pod's test/q2emu.py): FNV-1a 32 of URI, tab, context.
func TestCoverKey(t *testing.T) {
	h := uint32(2166136261)
	for _, b := range []byte("play\tq:50% off 12") {
		h = (h ^ uint32(b)) * 16777619
	}
	want := "0000000" + strconv.FormatUint(uint64(h), 16) + ".jpg"
	if got := rowFile(q2spot.Row{URI: "play", Context: "q:50% off 12"}); !strings.HasSuffix(want, got) || len(got) != 12 {
		t.Errorf("%s, want %s", got, want)
	}
}

func TestCoversInLists(t *testing.T) {
	r := newRig(t, "urls pages window art")
	r.d.covers.get = func(_ context.Context, u string) ([]byte, error) { return []byte(u), nil }
	r.signIn()
	p := r.do("songs")
	for i, row := range p.Rows {
		got := r.cover(row)
		if i < 3 { // Shuffle, Play in Order, Download All
			if got != icon(iconOf(row)) {
				t.Errorf("%s has no icon", row.Title)
			}
			continue
		}
		if got == "" {
			t.Fatalf("row %d has no file when the list is drawn", i)
		}
		if i < 3+coverFirst && got != "https://i.ytimg.com/vi/"+vid(i-3)+"/default.jpg" {
			t.Errorf("row %d on screen shows %.60q", i, got)
		}
	}
	for c := p.Cursor; c != ""; { // the whole window
		p = r.do("songs", c)
		c = p.Cursor
	}
	eventually(t, "covers never settled", settled(r.d.covers))
	row := q2spot.Row{URI: "play", Context: "lib 449"}
	if got := r.cover(row); !strings.Contains(got, vid(449)) {
		t.Errorf("last song of the window: %.60q", got)
	}
	r.do("songs", "450")
	eventually(t, "covers never settled", settled(r.d.covers))
	if r.cover(row) != "" || !strings.Contains(r.cover(q2spot.Row{URI: "play", Context: "lib 450"}), vid(450)) {
		t.Error("the second window's files")
	}
	c := r.d.covers
	if len(c.kept) > coversKept || len(c.kept) != len(c.order) {
		t.Errorf("%d covers kept", len(c.kept))
	}
	// two lists on: the first one's files are gone
	r.do("liked")
	r.do("search", "something")
	eventually(t, "covers never settled", settled(c))
	if r.cover(q2spot.Row{URI: "play", Context: "lib 450"}) != "" {
		t.Error("an old list's files left in /tmp")
	}
}

func TestNoCoversWithoutArt(t *testing.T) {
	r := newRig(t, "urls pages window")
	r.d.covers.get = func(context.Context, string) ([]byte, error) { t.Error("fetched"); return nil, errNoCover }
	r.signIn()
	r.do("songs")
	if _, err := os.Stat(filepath.Join(r.tmp, "q2-ytmusic.art")); err == nil {
		t.Error("files for a firmware that has no covers")
	}
}

// TestCoversSlowNetwork: the list doesn't wait for a network that hangs or is gone, every song has the
// plain cover, and one cover at a time is asked for while a song streams.
func TestCoversSlowNetwork(t *testing.T) {
	defer func(a, b time.Duration) { coverWait, coverWaitMore = a, b }(coverWait, coverWaitMore)
	coverWait, coverWaitMore = 50*time.Millisecond, 20*time.Millisecond
	r := newRig(t, "urls pages window art")
	c := r.d.covers
	release := make(chan struct{})
	var mu sync.Mutex
	asked := 0
	c.playing = func() bool { return true }
	c.get = func(context.Context, string) ([]byte, error) {
		mu.Lock()
		asked++
		mu.Unlock()
		<-release
		return nil, errors.New("no network")
	}
	r.signIn()
	began := time.Now()
	p := r.do("songs")
	if took := time.Since(began); took > time.Second {
		t.Errorf("the list took %v", took)
	}
	if r.cover(p.Rows[3]) != string(plainCover()) {
		t.Error("no plain cover")
	}
	mu.Lock()
	if asked != 1 {
		t.Errorf("%d at once while a song streams", asked)
	}
	mu.Unlock()
	close(release)
	eventually(t, "kept asking without a network", settled(c))
	mu.Lock()
	defer mu.Unlock()
	if asked != coverFails {
		t.Errorf("asked %d times", asked)
	}
}

func TestSquareCover(t *testing.T) {
	// a 4:3 frame with black bars: red in the middle, blue at the far sides
	img := image.NewRGBA(image.Rect(0, 0, 120, 90))
	for y := 12; y < 78; y++ {
		for x := 0; x < 120; x++ {
			c := color.RGBA{220, 0, 0, 255}
			if x < 20 || x >= 100 {
				c = color.RGBA{0, 0, 220, 255}
			}
			img.SetRGBA(x, y, c)
		}
	}
	var b bytes.Buffer
	jpeg.Encode(&b, img, nil)
	out, err := squareCover(b.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	got, _ := jpeg.Decode(bytes.NewReader(out))
	if got.Bounds() != image.Rect(0, 0, 64, 64) {
		t.Fatalf("size %v", got.Bounds())
	}
	for _, p := range [][2]int{{3, 3}, {60, 3}, {32, 32}, {3, 60}} {
		if red, _, blue, _ := got.At(p[0], p[1]).RGBA(); red>>8 < 150 || blue>>8 > 80 {
			t.Errorf("at %v: %v", p, got.At(p[0], p[1]))
		}
	}
	if _, err := squareCover([]byte("<html>")); err != errNoCover {
		t.Errorf("not a picture: %v", err)
	}
	if u := coverOf(yt.Track{ID: "abcdefghijk", Thumb: "https://lh3.googleusercontent.com/x=w120-h120-l90-rj"}); u != "https://lh3.googleusercontent.com/x=w64-h64-l90-rj" {
		t.Error(u)
	}
}
