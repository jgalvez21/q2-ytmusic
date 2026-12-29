package main

import (
	"context"
	"image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"q2-ytmusic/internal/yt"
)

// The icon and the song's page say what the player got: 256 kbps, or 128 when 256 was refused.
func TestQualityShownIsTheOneReceived(t *testing.T) {
	for _, tc := range []struct {
		refuse     bool
		icon, page string
	}{{false, "256", "Received: 256 kbps AAC"}, {true, "128", "Received: 128 kbps AAC"}} {
		r := newRig(t, "urls now")
		r.signIn()
		relay := badTube(t, r, func(w http.ResponseWriter, req *http.Request, n int) bool {
			if tc.refuse && req.URL.Query().Get("itag") == "141" {
				w.WriteHeader(403)
				return true
			}
			return false
		})
		_, streams := r.d.yt()
		streams.Premium = func(_ context.Context, id string) (yt.Stream, error) {
			return yt.Stream{URL: apiBase + "/video/" + id + "?itag=141", Mime: "audio/mp4", Itag: yt.PremiumItag,
				Size: songSize, Expires: time.Now().Add(time.Hour)}, nil
		}
		r.do("play", "lib 0")
		seq, _, ids, _ := readQueue(t, r.tmp)
		now := func(state string) {
			os.WriteFile(filepath.Join(r.tmp, "q2-ytmusic.now"), []byte(seq+"\t0\t"+state+"\t1\t200"), 0o644)
			r.d.showQuality()
		}
		shown := func() string {
			b, _ := os.ReadFile(filepath.Join(r.tmp, "q2-ytmusic.state"))
			return string(b)
		}
		now("playing")
		if strings.Contains(shown(), "bar=") {
			t.Errorf("an icon before anything was received: %q", shown())
		}
		res, err := http.Get(relay.URL + "/s/" + ids[0] + ".m4a")
		if err != nil {
			t.Fatal(err)
		}
		io.Copy(io.Discard, res.Body)
		res.Body.Close()
		now("playing")
		if !strings.Contains(shown(), "bar="+tc.icon+"\n") {
			t.Errorf("icon %q, want %s", shown(), tc.icon)
		}
		rows := r.do("npsong").Rows
		if last := rows[len(rows)-1]; last.Title != tc.page || !strings.Contains(last.Subtitle, "on average") {
			t.Errorf("page %+v", last)
		}
		now("stopped")
		if strings.Contains(shown(), "bar=") {
			t.Errorf("an icon after the music stopped: %q", shown())
		}
	}
}

// The firmware takes an icon of 40 x 20 px at most, and beside Wi-Fi, Bluetooth and the battery
// only 27 px are left before the clock (BATT_ROOM).
func TestQualityIcons(t *testing.T) {
	for _, n := range []string{"256", "128", "opus"} {
		f, err := os.Open("../../contrib/shanlingq2/bar-" + n + ".png")
		if err != nil {
			t.Fatal(err)
		}
		c, err := png.DecodeConfig(f)
		f.Close()
		if err != nil || c.Width > 27 || c.Height > 20 {
			t.Errorf("%s: %dx%d %v", n, c.Width, c.Height, err)
		}
	}
}
