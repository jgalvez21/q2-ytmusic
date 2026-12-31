package main

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// slowSolver puts a stand-in for qjs in the rig that takes load to start and then answers at once,
// noting each start: what loading YouTube's player costs on the Q2.
func (r *rig) slowSolver(load string) (starts func() int) {
	note := filepath.Join(r.tmp, "starts")
	script := `#!/bin/sh
echo x >> ` + note + `
sleep ` + load + `
echo '{"ready":true,"n":true,"sig":true}'
while read -r l; do
  id=$(echo "$l" | sed 's/.*"id":\([0-9]*\).*/\1/')
  [ -e ` + filepath.Join(r.tmp, "broken") + ` ] && { echo "{\"id\":$id,\"error\":\"broken\"}"; continue; }
  n=$(echo "$l" | sed 's/.*"n":\["\([^"]*\)"\].*/\1/')
  s=$(echo "$l" | sed 's/.*"sig":\["\([^"]*\)"\].*/\1/')
  printf '{"id":%s,"n":{"%s":"solved"},"sig":{"%s":"signed"}}\n' "$id" "$n" "$s"
done
`
	pdir := filepath.Join(r.dir, "player")
	os.MkdirAll(pdir, 0o755)
	for name, body := range map[string]string{"qjs": script, "serve.js": "x", "player/player.qbc": "x",
		"player/player.json": `{"id":"c271e571","variant":"tcl","sts":20740001,"made":"2026-12-29T00:00:00Z","qjs":"` + qjsVersion + `"}`} {
		os.WriteFile(filepath.Join(r.dir, name), []byte(body), 0o755)
	}
	return func() int { b, _ := os.ReadFile(note); return strings.Count(string(b), "x") }
}

// first asks for a song as the Q2's player does and gives up after patience; it says how long the
// song's first bytes took, 0 when they didn't come.
func first(t *testing.T, relay, id string, patience time.Duration) time.Duration {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), patience)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", relay+"/s/"+id+".m4a", nil)
	req.Header.Set("Range", "bytes=0-")
	began := time.Now()
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0
	}
	defer res.Body.Close()
	b := make([]byte, 4096)
	if _, err := io.ReadFull(res.Body, b); err != nil {
		return 0
	}
	if res.StatusCode != 206 || b[300] != songByte(300) {
		t.Fatalf("%s: HTTP %d, wrong bytes", id, res.StatusCode)
	}
	return time.Since(began)
}

// skipRig is a 3,200-song shuffle over a network where every request takes 250 ms.
func skipRig(t *testing.T) (r *rig, relay string, ids []string, starts func() int) {
	tvPremium = true
	t.Cleanup(func() { tvPremium = false })
	r = newRig(t, "urls now")
	r.signIn()
	starts = r.slowSolver("1.5")
	t.Cleanup(r.d.prem.stop)
	srv := badTube(t, r, func(http.ResponseWriter, *http.Request, int) bool {
		time.Sleep(250 * time.Millisecond)
		return false
	})
	stop, stopped := make(chan struct{}), make(chan struct{})
	go func() { r.d.getReady(stop); close(stopped) }()
	t.Cleanup(func() {
		close(stop)
		<-stopped
		eventually(t, "the last starts", func() bool {
			r.d.heads.mu.Lock()
			defer r.d.heads.mu.Unlock()
			return len(r.d.heads.under) == 0
		})
	})
	r.do("shuffle", "lib 0")
	_, _, ids, _ = readQueue(t, r.tmp)
	return r, srv.URL, ids, starts
}

// Pressing Next again before a song has started must not undo the work: the Premium solver, slow to
// load, starts once, and the song he stops at plays soon.
func TestSkipFastBeforeAnythingIsReady(t *testing.T) {
	_, relay, ids, starts := skipRig(t)
	for _, id := range ids[:8] {
		first(t, relay, id, 400*time.Millisecond)
	}
	took := first(t, relay, ids[8], 20*time.Second)
	t.Logf("the ninth song took %v, %d solver starts", took, starts())
	if took == 0 || took > 1500*time.Millisecond {
		t.Errorf("the song he stopped at took %v", took)
	}
	if n := starts(); n != 1 {
		t.Errorf("the solver started %d times", n)
	}
}

// Once a song plays, the next ones are ready: several presses of Next in a row each start at once.
func TestSkipFastWhilePlaying(t *testing.T) {
	r, relay, ids, _ := skipRig(t)
	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, "GET", relay+"/s/"+ids[0]+".m4a", nil)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	go io.Copy(io.Discard, res.Body)
	time.Sleep(6 * time.Second)
	cancel()
	if h, ok := r.d.heads.good(ids[1], "m4a"); !ok || int64(len(h.data)) < min(nextRange, songSize) {
		t.Errorf("%d KB of the next song ready", len(h.data)>>10)
	} else {
		wholeSongFrom(t, relay, ids[1])
	}
	for i, id := range ids[1:5] {
		took := first(t, relay, id, 20*time.Second)
		t.Logf("press %d: %v", i+1, took)
		if took == 0 || took > 150*time.Millisecond {
			t.Errorf("press %d: the song took %v to start", i+1, took)
		}
	}
}

// The next round's first songs are ready too, and are the ones it starts with.
func TestReadyAcrossRounds(t *testing.T) {
	r := newRig(t, "urls now")
	r.signIn()
	r.do("shuffle", "lib 0")
	q := r.d.q
	q.mu.Lock()
	defer q.mu.Unlock()
	n := len(q.all)
	first, ok := q.upcoming(n)
	if !ok || first.ID == q.all[n-1].ID {
		t.Fatalf("after the round's last song: %v %v", first.ID, ok)
	}
	if again, _ := q.upcoming(n); again.ID != first.ID {
		t.Error("the next round changed")
	}
	seen := map[string]bool{}
	for i := n; i < 2*n; i++ {
		s, _ := q.upcoming(i)
		seen[s.ID] = true
	}
	if len(seen) != libSize {
		t.Errorf("%d songs in the next round", len(seen))
	}
}

// Next pressed 200 times over, a few songs heard in between: every song asked for in the end plays.
func TestSkipManySongs(t *testing.T) {
	r, relay, ids, starts := skipRig(t)
	for i := 0; i < 200; i++ {
		if i%20 == 19 {
			if took := first(t, relay, ids[i], 20*time.Second); took == 0 {
				t.Fatalf("song %d never started", i)
			}
			continue
		}
		first(t, relay, ids[i], time.Duration(10+i%7*15)*time.Millisecond)
	}
	if n := starts(); n != 1 {
		t.Errorf("the solver started %d times", n)
	}
	r.d.heads.mu.Lock()
	defer r.d.heads.mu.Unlock()
	if n := len(r.d.heads.kept); n > 2*readyAhead {
		t.Errorf("%d songs kept in memory", n)
	}
}

// wholeSongFrom checks a song played from its ready part on, and a range within that part.
func wholeSongFrom(t *testing.T, relay, id string) {
	t.Helper()
	res, err := http.Get(relay + "/s/" + id + ".m4a")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	wholeSong(t, res.Body)
	req, _ := http.NewRequest("GET", relay+"/s/"+id+".m4a", nil)
	req.Header.Set("Range", "bytes=1000-1999")
	part, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer part.Body.Close()
	b, _ := io.ReadAll(part.Body)
	if part.StatusCode != 206 || len(b) != 1000 || b[0] != songByte(1000) || b[999] != songByte(1999) {
		t.Errorf("range 1000-1999: HTTP %d, %d bytes", part.StatusCode, len(b))
	}
}
