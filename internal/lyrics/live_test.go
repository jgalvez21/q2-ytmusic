package lyrics

import (
	"context"
	"net/http"
	"os"
	"testing"
	"time"
)

// The real LRCLIB, as YouTube Music names the songs: Q2YTM_LIVE=1 go test ./internal/lyrics -run Live -v
func TestLive(t *testing.T) {
	if os.Getenv("Q2YTM_LIVE") == "" {
		t.Skip("no Q2YTM_LIVE")
	}
	c := &Client{HTTP: http.DefaultClient, Base: "https://lrclib.net", Agent: "card-app-lyrics/1.0"}
	for _, s := range []Song{
		{"Despacito (feat. Daddy Yankee)", "Luis Fonsi", "", 229}, {"DtMF", "Bad Bunny", "DeBÍ TiRAR MáS FOToS", 238},
		{"Blinding Lights", "The Weeknd", "After Hours", 201}, {"De Música Ligera (Remasterizado 2007)", "Soda Stereo", "", 213},
		{"Here Comes The Sun (Remastered 2009)", "The Beatles", "Abbey Road", 186}, {"Yellow", "Coldplay", "Parachutes", 267},
		{"Bohemian Rhapsody", "Queen", "", 355}, {"Obsesión", "Aventura", "", 254}, {"No Such Song At All Xyz", "Nobody Qwerty", "", 200},
	} {
		began := time.Now()
		l, err := c.Find(context.Background(), s)
		t.Logf("%-40s kind %d, %d bytes, %v %v", s.Title, l.Kind, len(l.LRC), time.Since(began).Round(time.Millisecond), err)
		if err != nil || (l.Kind < Lines) != (s.Seconds == 200) {
			t.Errorf("%s: kind %d, %v", s.Title, l.Kind, err)
		}
		time.Sleep(300 * time.Millisecond)
	}
}
