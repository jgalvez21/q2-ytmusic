package main

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"q2-ytmusic/internal/yt"
)

// backRig is a queue whose Premium solver fails while broken(true).
func backRig(t *testing.T) (r *rig, ids []string, broken func(bool)) {
	tvPremium = true
	t.Cleanup(func() { tvPremium = false })
	r = newRig(t, "urls now")
	r.signIn()
	r.slowSolver("0")
	t.Cleanup(r.d.prem.stop)
	r.do("shuffle", "lib 0")
	_, _, ids, _ = readQueue(t, r.tmp)
	return r, ids, func(on bool) {
		if on {
			os.WriteFile(filepath.Join(r.tmp, "broken"), nil, 0o644)
		} else {
			os.Remove(filepath.Join(r.tmp, "broken"))
		}
	}
}

// ready makes a song ready and says its itag.
func (r *rig) ready(id string) int {
	r.t.Helper()
	h, err := r.d.heads.get(context.Background(), id, "m4a", false)
	if err != nil {
		r.t.Fatal(err)
	}
	return h.st.Itag
}

// readyAll is getReady without its waits.
func (r *rig) readyAll() {
	r.t.Helper()
	for i := 0; ; i++ {
		id, format, begun, ok := r.d.q.nextToReady()
		if !ok {
			return
		}
		if i > 50 {
			r.t.Fatal("the songs ahead are made ready over and over")
		}
		if begun {
			r.d.heads.more(context.Background(), id, format)
		} else {
			r.ready(id)
		}
	}
}

// A moment's trouble, which hits all the songs being made ready at once, costs a minute of 256 kbps
// and not twenty; and the songs that got 128 kbps meanwhile don't keep it.
func TestBackTo256(t *testing.T) {
	r, ids, broken := backRig(t)
	broken(true)
	r.d.q.asked(ids[0])
	r.readyAll()
	if got := time.Until(r.d.prem.pauseTill); got <= 0 || got > 2*time.Minute {
		t.Fatalf("paused for %v", got)
	}
	broken(false)
	r.d.prem.pauseTill = time.Now()

	r.d.q.asked(ids[1])
	r.readyAll()
	if got := r.ready(ids[1]); got != 140 {
		t.Errorf("the song playing changed to itag %d under the player", got)
	}
	for i := 2; i <= 1+readyAhead; i++ {
		if got := r.ready(ids[i]); got != yt.PremiumItag {
			t.Errorf("song %d ahead: itag %d", i-1, got)
		}
	}
	// the first ones, played again later
	r.d.q.asked(ids[20])
	r.readyAll()
	if got := r.ready(ids[0]); got != yt.PremiumItag {
		t.Errorf("played again: itag %d", got)
	}
}

// While it goes on failing the pauses grow, once for each and not for each song under way.
func TestPremiumPausesGrow(t *testing.T) {
	r, ids, broken := backRig(t)
	broken(true)
	p, last := r.d.prem, time.Duration(0)
	for i, id := range ids[:len(failPauses)+3] {
		r.ready(id)
		if i < 2 {
			continue
		}
		got := time.Until(p.pauseTill).Round(time.Minute)
		if want := failPauses[min(i-2, len(failPauses)-1)]; got != want || got < last {
			t.Errorf("failure %d: paused for %v, want %v", i+1, got, want)
		}
		last, p.pauseTill = got, time.Now()
	}
	broken(false)
	if got := r.ready(ids[10]); got != yt.PremiumItag || p.pauses != 0 {
		t.Errorf("itag %d, %d pauses counted", got, p.pauses)
	}
}

// An account that got 256 kbps is Premium: three songs without it are no reason for an hour of 128.
func TestPremiumAccountAskedAgainSoon(t *testing.T) {
	r, ids, _ := backRig(t)
	r.ready(ids[0])
	tvPremium = false
	for _, id := range ids[1:4] {
		r.ready(id)
	}
	if got := time.Until(r.d.prem.notPrem); got <= 0 || got > 5*time.Minute {
		t.Errorf("not asked again for %v", got)
	}
}

// A 128 kbps song whose URL is refused midway goes on at 128, also when 256 works again.
func TestRefusedMidwayStays128(t *testing.T) {
	r, ids, broken := backRig(t)
	refuse := false
	badTube(t, r, func(w http.ResponseWriter, _ *http.Request, _ int) bool {
		if refuse {
			refuse = false
			w.WriteHeader(403)
			return true
		}
		return false
	})
	broken(true)
	h, err := r.d.heads.get(context.Background(), ids[1], "m4a", false)
	if err != nil || h.st.Itag != 140 {
		t.Fatalf("itag %d %v", h.st.Itag, err)
	}
	broken(false)
	refuse = true
	st := h.st
	if _, err := r.d.fetchRange(context.Background(), &st, h.size, ids[1], "m4a", 200<<10, 210<<10, func([]byte) {}); err != nil || st.Itag != 140 {
		t.Errorf("itag %d, %v", st.Itag, err)
	}
	if got := r.ready(ids[1]); got != 140 { // a seek after it
		t.Errorf("then itag %d", got)
	}
}
