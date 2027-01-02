package lyrics

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const file = `version: '1.0'
metadata:
  title: Prueba
  duration_ms: 20000
lines:
- text: Uno dos
  start_ms: 1500
  end_ms: 3000
  words:
  - text: 'Uno '
    start_ms: 1500
  - text: dos
    start_ms: 2100
- text: 'It''s: "three"'
  start_ms: 61000
  end_ms: 62000
  words:
  - text: 'It''s: '
    start_ms: 61000
  - text: '"three"'
    start_ms: 61500
- text: No
  start_ms: 63000
  end_ms: 64000
- text: ''
  start_ms: 65000
- text: Wrong words
  start_ms: 66000
  words:
  - text: Others
    start_ms: 66000
plain: |
  lines:
  Uno dos
`

func TestWordLRC(t *testing.T) {
	got, ok := wordLRC(file)
	want := "[00:01.500]<00:01.500>Uno <00:02.100>dos<00:03.000>\n" +
		"[01:01.000]<01:01.000>It's: <01:01.500>\"three\"<01:02.000>\n" +
		"[01:03.000]No\n[01:06.000]Wrong words\n"
	if !ok || got != want {
		t.Errorf("%v\n%s", ok, got)
	}
	for _, bad := range []string{"", "lines: []", "lines:\n- text: |\n    a\n  start_ms: 1", "lines:\n- text: a\n  start_ms: x",
		"lines:\n- text: a\n  start_ms: 1\n", "lines:\n  words:\n  - text: a", "lines:\n- text: 'a\n    b'\n  start_ms: 1"} {
		if got, ok := wordLRC(bad); ok {
			t.Errorf("%q gave %q", bad, got)
		}
	}
}

// Real records, when a folder of them is given: every line keeps its text and, timed by the word, its words.
func TestRealFiles(t *testing.T) {
	dir := os.Getenv("Q2_LYRICSFILES")
	if dir == "" {
		t.Skip("no Q2_LYRICSFILES")
	}
	names, _ := filepath.Glob(filepath.Join(dir, "*.json"))
	for _, n := range names {
		b, _ := os.ReadFile(n)
		var r struct {
			File string `json:"lyricsfile"`
		}
		json.Unmarshal(b, &r)
		lrc, ok := wordLRC(r.File)
		lines, _ := fileLines(r.File)
		timed := 0
		for _, l := range lines {
			if l.timed() {
				timed++
			}
		}
		if !ok || timed != len(lines) {
			t.Errorf("%s: %v, %d of %d lines by the word", n, ok, timed, len(lines))
		}
		os.WriteFile(strings.TrimSuffix(n, ".json")+".lrc", []byte(lrc), 0o644)
	}
}

func TestSameSong(t *testing.T) {
	for _, x := range []struct {
		title, artist, other, by string
		same                     bool
	}{
		{"Despacito (feat. Daddy Yankee)", "Luis Fonsi", "Despacito", "Luis Fonsi, Daddy Yankee", true},
		{"Here Comes The Sun (Remastered 2009)", "The Beatles", "Here Comes the Sun - Remastered 2009", "The Beatles", true},
		{"Yellow", "Coldplay", "Coldplay - Yellow", "Coldplay", true},
		{"Antología", "Shakira", "Antologia", "Shakira", true},
		{"Yellow", "Coldplay", "Yellow (Live in Buenos Aires)", "Coldplay", false},
		{"Yellow", "Coldplay", "Yellow - Live", "Coldplay", false},
		{"Yellow", "Coldplay", "Yellow", "Someone Else", false},
		{"Levitating", "Dua Lipa", "Levitating (Remix)", "Dua Lipa", false},
		{"Simon Says", "Drax Project & Six60", "Simon Says", "Six60", true},
	} {
		if got := key(x.title, x.artist) == key(x.other, x.by) && sameArtist(x.artist, x.by); got != x.same {
			t.Errorf("%s/%s and %s/%s: %v", x.title, x.artist, x.other, x.by, got)
		}
	}
}

func TestFind(t *testing.T) {
	status := 200
	search := `[{"id":1,"trackName":"Song","artistName":"A","duration":200,"hasSyncedLyrics":true,"hasPlainLyrics":true},
		{"id":2,"trackName":"Song","artistName":"A","duration":230,"hasWordSync":true},
		{"id":3,"trackName":"Song (Live)","artistName":"A","duration":200,"hasWordSync":true},
		{"id":5,"trackName":"Song","artistName":"A","duration":null,"hasWordSync":true},
		{"id":4,"trackName":"Song","artistName":"A","duration":201.5,"hasWordSync":true}]`
	asked := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if status != 200 {
			w.Header().Set("Retry-After", "70")
			w.WriteHeader(status)
			return
		}
		if r.URL.Path == "/api/v2/search" {
			fmt.Fprint(w, search)
			return
		}
		asked = r.URL.Path
		json.NewEncoder(w).Encode(map[string]any{"hasWordSync": asked == "/api/get/4", "lyricsfile": file, "syncedLyrics": "[00:01.00]Uno", "plainLyrics": "Uno"})
	}))
	defer srv.Close()
	c := &Client{HTTP: srv.Client(), Base: srv.URL, Agent: "test"}
	s := Song{Title: "Song", Artist: "A", Seconds: 200}
	l, err := c.Find(context.Background(), s)
	if err != nil || l.Kind != Words || asked != "/api/get/4" {
		t.Errorf("%+v %v, asked %s", l, err, asked)
	}
	search = `[{"id":1,"trackName":"Song","artistName":"A","duration":200,"hasSyncedLyrics":true}]`
	if l, err = c.Find(context.Background(), s); err != nil || l.Kind != Lines || l.LRC != "[00:01.00]Uno" {
		t.Errorf("%+v %v", l, err)
	}
	search = `[]`
	if l, err = c.Find(context.Background(), s); err != nil || l.Kind != None {
		t.Errorf("%+v %v", l, err)
	}
	status = 429
	var busy *Busy
	if _, err = c.Find(context.Background(), s); !errors.As(err, &busy) || busy.After != 70*time.Second {
		t.Errorf("%v", err)
	}
}
