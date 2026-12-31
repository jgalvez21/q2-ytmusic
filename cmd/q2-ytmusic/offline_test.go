package main

import (
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"q2-ytmusic/internal/yt"
)

// wifi is a network that can be gone, with the error the Q2 gives then (José's log.txt, 2026-12-31).
type wifi struct {
	gone atomic.Bool
	http.RoundTripper
}

func (w *wifi) CloseIdleConnections() {}

func (w *wifi) RoundTrip(r *http.Request) (*http.Response, error) {
	if w.gone.Load() {
		return nil, &net.OpError{Op: "dial", Net: "tcp", Err: &net.DNSError{Name: "www.youtube.com", Server: "[::1]:53",
			Err: "dial udp [::1]:53: socket: address family not supported by protocol"}}
	}
	return w.RoundTripper.RoundTrip(r)
}

func offlineRig(t *testing.T) (*rig, []string, *wifi) {
	r, ids, _ := backRig(t)
	w := &wifi{RoundTripper: r.d.http.Transport}
	r.d.http = &http.Client{Transport: w}
	r.d.mu.Lock()
	r.d.rebuildClient()
	r.d.mu.Unlock()
	return r, ids, w
}

// Without a network the songs ahead wait for it: nothing is blamed on Premium, and all get 256 kbps
// once it is back, without a press or a restart.
func TestOfflineIsNotPremiumsFault(t *testing.T) {
	r, ids, w := offlineRig(t)
	defer func(d time.Duration) { offlineAgain = d }(offlineAgain)
	offlineAgain = 50 * time.Millisecond
	w.gone.Store(true)
	stop, stopped := make(chan struct{}), make(chan struct{})
	go func() { r.d.getReady(stop); close(stopped) }()
	defer func() { close(stop); <-stopped }()
	r.d.q.asked(ids[0])
	time.Sleep(600 * time.Millisecond)
	p := r.d.prem
	p.mu.Lock()
	if p.fails != 0 || !p.pauseTill.IsZero() {
		t.Errorf("%d failures, paused till %v", p.fails, p.pauseTill)
	}
	p.mu.Unlock()
	w.gone.Store(false)
	at256 := func() (n int) {
		for _, id := range ids[:1+readyAhead] {
			if h, ok := r.d.heads.good(id, "m4a"); ok && h.st.Itag == yt.PremiumItag {
				n++
			}
		}
		return n
	}
	for till := time.Now().Add(20 * time.Second); at256() < 1+readyAhead; time.Sleep(50 * time.Millisecond) { // each at its pace, ahead.go
		if time.Now().After(till) {
			t.Fatalf("%d songs at 256", at256())
		}
	}
	b, _ := os.ReadFile(r.d.path("log.txt"))
	if s := string(b); strings.Count(s, "no network") != 1 || strings.Count(s, "network back") != 1 || strings.Contains(s, "didn't start") {
		t.Errorf("log.txt:\n%s", s)
	}
}

// The player's song waits for a network that is back soon, and is let go before the player's own
// six seconds are over when it isn't.
func TestOfflineSongWaits(t *testing.T) {
	r, ids, w := offlineRig(t)
	relay := httptest.NewServer(http.HandlerFunc(r.d.serveRelay))
	defer relay.Close()
	w.gone.Store(true)
	time.AfterFunc(1500*time.Millisecond, func() { w.gone.Store(false) })
	if took := first(t, relay.URL, ids[0], 6*time.Second); took < time.Second {
		t.Fatalf("it started after %v", took)
	}
	if got := r.ready(ids[0]); got != yt.PremiumItag {
		t.Errorf("itag %d", got)
	}
	w.gone.Store(true)
	began := time.Now()
	res, err := http.Get(relay.URL + "/s/" + ids[1] + ".m4a")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if took := time.Since(began); res.StatusCode != http.StatusBadGateway || took < 4*time.Second || took > 5800*time.Millisecond {
		t.Errorf("HTTP %d after %v", res.StatusCode, took)
	}
}

func TestOfflineSays(t *testing.T) {
	err := error(&net.DNSError{Err: "dial udp [::1]:53: socket: address family not supported by protocol"})
	if got := errText(err); !strings.HasPrefix(got, "No internet") {
		t.Errorf("%q", got)
	}
	if yt.Offline(errors.New("solver ended")) || yt.Offline(&yt.APIError{HTTP: 403}) || yt.Offline(nil) {
		t.Error("taken for no network")
	}
}
