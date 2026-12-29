package yt

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type fakeSolver struct {
	calls  int
	n, sig []string
}

func (f *fakeSolver) Solve(_ context.Context, n, sig []string) (map[string]string, map[string]string, error) {
	f.calls++
	f.n, f.sig = n, sig
	no, so := map[string]string{}, map[string]string{}
	for _, v := range n {
		no[v] = "N-" + v
	}
	for _, v := range sig {
		so[v] = "SIG-" + v
	}
	return no, so, nil
}

func TestResolvePremium(t *testing.T) {
	var body map[string]any
	var hdr http.Header
	_, c := newFake(t, func(ep string, b map[string]any, r *http.Request) any {
		body, hdr = b, r.Header
		cipher := url.Values{"s": {"SCRAMBLED"}, "sp": {"sig"}, "url": {"https://rr1.googlevideo.com/videoplayback?expire=1700003600&itag=141&n=abcdef"}}
		return map[string]any{"playabilityStatus": map[string]any{"status": "OK"}, "streamingData": map[string]any{"adaptiveFormats": []any{
			map[string]any{"itag": 140, "mimeType": "audio/mp4", "signatureCipher": "s=x&url=https%3A%2F%2Fx"},
			map[string]any{"itag": 141, "mimeType": "audio/mp4; codecs=\"mp4a.40.2\"", "bitrate": 260000, "contentLength": "8000000",
				"signatureCipher": cipher.Encode()},
		}}}
	})
	s := &fakeSolver{}
	st, err := c.ResolvePremium(context.Background(), s, PremiumPlayer{ID: "c271e571", STS: 20740001}, id(3))
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(st.URL)
	if u.Query().Get("n") != "N-abcdef" || u.Query().Get("sig") != "SIG-SCRAMBLED" || st.Itag != 141 || st.Size != 8000000 || st.UserAgent != TVPlayer.UserAgent {
		t.Errorf("stream %+v", st)
	}
	if s.calls != 1 || len(s.n) != 1 || len(s.sig) != 1 {
		t.Errorf("solver asked %d times: %v %v", s.calls, s.n, s.sig)
	}
	if got := str(body, "playbackContext", "contentPlaybackContext", "signatureTimestamp"); got != "20740001" {
		t.Errorf("STS %q", got)
	}
	if str(body, "context", "client", "clientName") != "TVHTML5" || hdr.Get("X-YouTube-Client-Name") != "7" ||
		!strings.HasPrefix(hdr.Get("Authorization"), "SAPISIDHASH ") || hdr.Get("X-Origin") != "https://www.youtube.com" || hdr.Get("Cookie") == "" {
		t.Errorf("request %v %v", body["context"], hdr)
	}
}

func TestResolvePremiumNotPremium(t *testing.T) {
	_, c := newFake(t, func(ep string, b map[string]any, r *http.Request) any {
		return map[string]any{"playabilityStatus": map[string]any{"status": "OK"}, "streamingData": map[string]any{"adaptiveFormats": []any{
			map[string]any{"itag": 140, "mimeType": "audio/mp4", "url": "https://x/140"}}}}
	})
	if _, err := c.ResolvePremium(context.Background(), &fakeSolver{}, PremiumPlayer{STS: 20740001}, id(3)); !errors.Is(err, ErrNotPremium) {
		t.Errorf("got %v", err)
	}
	signedOut := New(c.HTTP, "", "0", "")
	if _, err := signedOut.ResolvePremium(context.Background(), &fakeSolver{}, PremiumPlayer{STS: 1}, id(3)); !errors.Is(err, ErrSignedOut) {
		t.Errorf("signed out: %v", err)
	}
}

func TestStreamsFallBackFromPremium(t *testing.T) {
	_, c := newFake(t, func(ep string, b map[string]any, r *http.Request) any {
		return map[string]any{"playabilityStatus": map[string]any{"status": "OK"}, "streamingData": map[string]any{"adaptiveFormats": []any{
			map[string]any{"itag": 140, "mimeType": "audio/mp4", "url": "https://x/140?expire=4000000000"}}}}
	})
	tried := 0
	s := &Streams{C: c, Premium: func(context.Context, string) (Stream, error) { tried++; return Stream{}, errors.New("solver broke") }}
	st, err := s.Get(context.Background(), id(4), "m4a")
	if err != nil || st.Itag != 140 || tried != 1 {
		t.Fatalf("%+v %v tried %d", st, err, tried)
	}
	s2 := &Streams{C: c, Premium: func(context.Context, string) (Stream, error) {
		return Stream{URL: "https://p/141?expire=4000000000", Itag: 141}, nil
	}}
	if st, _ := s2.Get(context.Background(), id(5), "m4a"); st.Itag != 141 {
		t.Errorf("premium not used: %+v", st)
	}
}

func TestLoadPremiumPlayer(t *testing.T) {
	dir := t.TempDir()
	if _, err := LoadPremiumPlayer(dir); !errors.Is(err, ErrNoPlayer) {
		t.Errorf("empty: %v", err)
	}
	b, _ := json.Marshal(map[string]any{"id": "c271e571", "variant": "tcl", "sts": 20740001, "qjs": "quickjs-ng 0.18.0"})
	os.WriteFile(filepath.Join(dir, "player.json"), b, 0o644)
	if _, err := LoadPremiumPlayer(dir); !errors.Is(err, ErrNoPlayer) {
		t.Errorf("no qbc: %v", err)
	}
	os.WriteFile(filepath.Join(dir, "player.qbc"), []byte("x"), 0o644)
	p, err := LoadPremiumPlayer(dir)
	if err != nil || p.ID != "c271e571" || p.STS != 20740001 || p.Bytecode != dir+"/player.qbc" {
		t.Errorf("%+v %v", p, err)
	}
}

// TestSolverQuickJS runs the real solver: QuickJS, serve.js and a compiled player. It needs files
// this repo doesn't hold (YouTube's player is YouTube's), so it runs only when Q2YTM_SOLVER names a
// folder with qjs, serve.js, player.qbc and answers.json ({"n":{in:out},"sig":{in:out}}).
func TestSolverQuickJS(t *testing.T) {
	dir := os.Getenv("Q2YTM_SOLVER")
	if dir == "" {
		t.Skip("Q2YTM_SOLVER not set")
	}
	var want struct{ N, Sig map[string]string }
	b, err := os.ReadFile(filepath.Join(dir, "answers.json"))
	if err != nil || json.Unmarshal(b, &want) != nil {
		t.Fatal("answers.json", err)
	}
	s := &Solver{QJS: filepath.Join(dir, "qjs"), Script: filepath.Join(dir, "serve.js"), Player: filepath.Join(dir, "player.qbc"), MemKB: 24 << 10}
	defer s.Stop()
	for round := 0; round < 3; round++ {
		var n, sig []string
		for k := range want.N {
			n = append(n, k)
		}
		for k := range want.Sig {
			sig = append(sig, k)
		}
		gotN, gotSig, err := s.Solve(context.Background(), n, sig)
		if err != nil {
			t.Fatal(err)
		}
		for k, v := range want.N {
			if gotN[k] != v {
				t.Errorf("n %s: %s, want %s", k, gotN[k], v)
			}
		}
		for k, v := range want.Sig {
			if gotSig[k] != v {
				t.Errorf("sig %s: %s, want %s", k[:8], gotSig[k], v)
			}
		}
	}
	if !s.Running() {
		t.Error("the solver should stay up between requests")
	}
	s.Stop()
	if _, _, err := s.Solve(context.Background(), []string{"rYKKd90cGmViBQaX"}, nil); err != nil {
		t.Errorf("after a stop, the next request starts it again: %v", err)
	}
}

// Cookies YouTube doesn't take are the sign-in's fault, not a lack of Premium.
func TestResolvePremiumSignedOut(t *testing.T) {
	_, c := newFake(t, func(ep string, b map[string]any, r *http.Request) any {
		return map[string]any{"playabilityStatus": map[string]any{"status": "OK"},
			"responseContext": map[string]any{"serviceTrackingParams": []any{map[string]any{"params": []any{map[string]any{"key": "logged_in", "value": "0"}}}}},
			"streamingData":   map[string]any{"adaptiveFormats": []any{map[string]any{"itag": 140, "mimeType": "audio/mp4", "url": "https://x/140"}}}}
	})
	if _, err := c.ResolvePremium(context.Background(), &fakeSolver{}, PremiumPlayer{STS: 20740001}, id(3)); !errors.Is(err, ErrSignedOut) {
		t.Fatal(err)
	}
}
