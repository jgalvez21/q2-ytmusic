package yt

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestLyrics(t *testing.T) {
	timed := `{"lyricLine":"Uno","cueRange":{"startTimeMilliseconds":"1500"}},{"lyricLine":"Dos","cueRange":{"startTimeMilliseconds":"2500"}}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		if r.Header.Get("Cookie") != "" || r.Header.Get("X-Goog-FieldMask") == "" {
			t.Errorf("%s asked with %v", r.URL.Path, r.Header)
		}
		if r.URL.Path == "/youtubei/v1/next" {
			if body["videoId"] == "none" {
				w.Write([]byte(`{}`))
				return
			}
			w.Write([]byte(`{"tabs":[{"tabRenderer":{}},{"tabRenderer":{"endpoint":{"browseEndpoint":{"browseId":"MPLYt_x"}}}}]}`))
			return
		}
		if body["browseId"] != "MPLYt_x" {
			t.Errorf("asked for %v", body["browseId"])
		}
		w.Write([]byte(`{"contents":{"model":{"timedLyricsData":[` + timed + `]}}}`))
	}))
	defer srv.Close()
	c := New(srv.Client(), "SAPISID=abc", "", "").Anonymous()
	c.MusicBase = srv.URL
	l, ok, err := c.Lyrics(context.Background(), "x")
	if err != nil || !ok || len(l) != 2 || l[1] != (LyricLine{2500, "Dos"}) {
		t.Errorf("%v %v %v", l, ok, err)
	}
	timed = `{"lyricLine":"Uno"},{"lyricLine":"Dos"}`
	if l, ok, err = c.Lyrics(context.Background(), "x"); err != nil || ok || len(l) != 2 {
		t.Errorf("plain: %v %v %v", l, ok, err)
	}
	if l, ok, err = c.Lyrics(context.Background(), "none"); err != nil || ok || len(l) != 0 {
		t.Errorf("none: %v %v %v", l, ok, err)
	}
}
