package yt

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// YouTube takes a player request without a visitor id for a bot's, and an id can stop being good.
func TestPlayerAsksForAVisitorFirst(t *testing.T) {
	var mu sync.Mutex
	given, good, players := 0, "", 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if strings.HasSuffix(r.URL.Path, "/visitor_id") {
			given++
			good = fmt.Sprint("V", given)
			if r.Header.Get("Cookie") != "" {
				good += "-account"
			}
			json.NewEncoder(w).Encode(map[string]any{"responseContext": map[string]any{"visitorData": good}})
			return
		}
		players++
		if v := r.Header.Get("X-Goog-Visitor-Id"); v == "" || v != good {
			json.NewEncoder(w).Encode(map[string]any{"playabilityStatus": map[string]any{
				"status": "LOGIN_REQUIRED", "reason": "Sign in to confirm you’re not a bot"}})
			return
		}
		json.NewEncoder(w).Encode(map[string]any{
			// a player's own id must not replace the one that works
			"responseContext":   map[string]any{"visitorData": "player"},
			"playabilityStatus": map[string]any{"status": "OK"},
		})
	}))
	defer srv.Close()
	c := New(srv.Client(), "SAPISID=abc; SID=x", "0", "")
	c.MusicBase, c.YTBase = srv.URL, srv.URL
	ask := func(signedIn bool) string {
		t.Helper()
		resp, err := c.askPlayer(context.Background(), http.Header{}, map[string]any{}, signedIn)
		if err != nil {
			t.Fatal(err)
		}
		return str(resp, "playabilityStatus", "status")
	}
	for i := 0; i < 2; i++ {
		if st := ask(false); st != "OK" {
			t.Fatal("anonymous:", st)
		}
	}
	if given != 1 || players != 2 || c.visitor != "" || strings.Contains(c.anonVisitor, "account") {
		t.Fatalf("%d ids for %d requests, account %q, anonymous %q", given, players, c.visitor, c.anonVisitor)
	}
	if st := ask(true); st != "OK" || c.visitor != "V2-account" || c.anonVisitor != "V1" {
		t.Fatalf("signed in: %s, account %q, anonymous %q", st, c.visitor, c.anonVisitor)
	}
	// the anonymous id is no longer good: a new one is had, after one more try
	players = 0
	if st := ask(false); st != "OK" || c.anonVisitor != "V3" || players != 3 {
		t.Fatalf("stale id: %s, %q, %d requests", st, c.anonVisitor, players)
	}
}
