package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"q2-ytmusic/internal/q2"
	"q2-ytmusic/internal/q2spot"
)

const (
	libSize  = 3200
	pageSize = 100
	songSize = 3_000_000
)

func vid(n int) string { return fmt.Sprintf("v%010d", n) }

func ytTrack(n int) map[string]any {
	col := func(text, page string) map[string]any {
		r := map[string]any{"text": text}
		if page != "" {
			r["navigationEndpoint"] = map[string]any{"browseEndpoint": map[string]any{"browseId": "x",
				"browseEndpointContextSupportedConfigs": map[string]any{"browseEndpointContextMusicConfig": map[string]any{"pageType": page}}}}
		}
		return map[string]any{"musicResponsiveListItemFlexColumnRenderer": map[string]any{"text": map[string]any{"runs": []any{r}}}}
	}
	var menu []any // as large as YouTube's own, for mem_test.go
	if os.Getenv("Q2MEM") != "" {
		for i := range 10 {
			menu = append(menu, map[string]any{"menuNavigationItemRenderer": map[string]any{"text": map[string]any{"runs": []any{map[string]any{"text": "Start radio"}}},
				"icon": map[string]any{"iconType": "MIX"}, "trackingParams": strings.Repeat("CIYBEMn0AhgA", 12) + strconv.Itoa(n*i)}})
		}
	}
	return map[string]any{"musicResponsiveListItemRenderer": map[string]any{
		"menu":             menu,
		"playlistItemData": map[string]any{"videoId": vid(n)},
		"flexColumns": []any{col(fmt.Sprintf("Song number %d with a fairly long title for size", n), ""),
			col(fmt.Sprintf("Artist %d", n%40), "MUSIC_PAGE_TYPE_ARTIST"), col(fmt.Sprintf("Album %d", n%90), "MUSIC_PAGE_TYPE_ALBUM")},
		"fixedColumns": []any{map[string]any{"musicResponsiveListItemFixedColumnRenderer": map[string]any{"text": map[string]any{"runs": []any{map[string]any{"text": "3:20"}}}}}},
	}}
}

func ytTwoRow(title, id, params string) map[string]any {
	return map[string]any{"musicTwoRowItemRenderer": map[string]any{"title": map[string]any{"runs": []any{map[string]any{"text": title}}},
		"navigationEndpoint": map[string]any{"browseEndpoint": map[string]any{"browseId": id, "params": params}}}}
}

// ytShelf is a titled shelf; with chartsMore its More button opens the charts.
func ytShelf(title, chartsMore string, items ...any) map[string]any {
	h := map[string]any{"title": map[string]any{"runs": []any{map[string]any{"text": title}}}}
	if chartsMore != "" {
		h["moreContentButton"] = map[string]any{"buttonRenderer": map[string]any{"navigationEndpoint": map[string]any{
			"browseEndpoint": map[string]any{"browseId": "FEmusic_charts", "params": chartsMore}}}}
	}
	return map[string]any{"musicCarouselShelfRenderer": map[string]any{"header": map[string]any{"musicCarouselShelfBasicHeaderRenderer": h}, "contents": items}}
}

var gotFeedback, created, added []string

// The TV client's answers (premium.go): whether it offers 256k, what it was asked, what googlevideo saw.
var (
	tvPremium    bool
	tvPlayers    []string
	videoQueries []url.Values
	videoMu      sync.Mutex
	premiumS     = strings.Repeat("0123456789abcdef", 7)[:107]
)

func str(v any, path ...string) string { return fmt.Sprint(get(v, path...)) }

func get(v any, path ...string) any {
	for _, k := range path {
		m, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		v = m[k]
	}
	return v
}

func songByte(i int64) byte { return byte(i*7 + i/251) }

// fakeYT is YouTube Music's API, its player and googlevideo, enough for the app.
func fakeYT(t *testing.T) *httptest.Server {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/video/") {
			videoMu.Lock()
			videoQueries = append(videoQueries, r.URL.Query())
			videoMu.Unlock()
			rng := strings.TrimPrefix(r.Header.Get("Range"), "bytes=")
			a, b, _ := strings.Cut(rng, "-")
			s, _ := strconv.ParseInt(a, 10, 64)
			e, err := strconv.ParseInt(b, 10, 64)
			if err != nil || e >= songSize {
				e = songSize - 1
			}
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", s, e, songSize))
			w.WriteHeader(206)
			buf := make([]byte, e-s+1)
			for i := range buf {
				buf[i] = songByte(s + int64(i))
			}
			w.Write(buf)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/") || r.Header.Get("X-Goog-FieldMask") != "" {
			w.Write([]byte("{}")) // no lyrics, by LRCLIB or by YouTube Music
			return
		}
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		ep := strings.TrimPrefix(r.URL.Path, "/youtubei/v1/")
		in := map[string]any{"serviceTrackingParams": []any{map[string]any{"params": []any{map[string]any{"key": "logged_in", "value": "1"}}}}}
		var out map[string]any
		page := func(from, to int, next string) []any {
			var items []any
			for n := from; n < to; n++ {
				items = append(items, ytTrack(n))
			}
			if next != "" {
				items = append(items, map[string]any{"continuationItemRenderer": map[string]any{"continuationEndpoint": map[string]any{
					"continuationCommand": map[string]any{"token": next}}}})
			}
			return items
		}
		switch {
		case ep == "account/account_menu":
			out = map[string]any{"responseContext": in, "actions": []any{map[string]any{"accountName": map[string]any{"runs": []any{map[string]any{"text": "Tester"}}}}}}
		case ep == "browse" && body["browseId"] == "FEmusic_liked_videos":
			out = map[string]any{"responseContext": in, "contents": map[string]any{"musicShelfRenderer": map[string]any{"contents": page(0, pageSize, "lib:100")}}}
		case ep == "browse" && fakeSection[str(body, "browseId")] != nil:
			out = fakeSection[str(body, "browseId")](r.URL.Query().Get("ctoken"))
			if out == nil {
				w.WriteHeader(500)
				return
			}
			out["responseContext"] = in
		case ep == "browse" && body["browseId"] == "VLLM":
			// Liked: 50 songs, half of them in the library too
			out = map[string]any{"responseContext": in, "contents": map[string]any{"musicPlaylistShelfRenderer": map[string]any{"contents": page(libSize-25, libSize+25, "")}}}
		case ep == "browse" && body["browseId"] == "FEmusic_home":
			out = map[string]any{"responseContext": in, "contents": []any{
				ytShelf("Quick picks | 100%", "", page(8000, 8030, "")...),
				ytShelf("Listen again", "", ytTwoRow("An Album", "MPREb_a", ""), ytTwoRow("A Mix", "VLRDTMAKmix", ""), ytTrack(8100))}}
		case ep == "browse" && body["browseId"] == "FEmusic_explore":
			nav := map[string]any{"musicNavigationButtonRenderer": map[string]any{"buttonText": map[string]any{"runs": []any{map[string]any{"text": "Charts"}}},
				"clickCommand": map[string]any{"browseEndpoint": map[string]any{"browseId": "FEmusic_charts", "params": "ab%3D"}}}}
			out = map[string]any{"responseContext": in, "contents": []any{map[string]any{"gridRenderer": map[string]any{"items": []any{nav}}},
				ytShelf("Charts again", "ab%3D", ytTwoRow("Top 100", "VLPLtop", "")), ytShelf("Trending", "", ytTrack(8200))}}
		case ep == "browse" && body["browseId"] == "FEmusic_charts":
			if body["params"] != "ab%3D" {
				t.Errorf("charts asked with %v", body["params"])
			}
			out = map[string]any{"responseContext": in, "contents": []any{ytShelf("Charts", "", ytTwoRow("Top 100", "VLPLtop", ""))}}
		case ep == "browse" && (body["browseId"] == "MPREb_a" || body["browseId"] == "VLRDTMAKmix"):
			out = map[string]any{"responseContext": in, "contents": map[string]any{"musicShelfRenderer": map[string]any{"contents": page(8300, 8310, "")}}}
		case ep == "browse" && body["continuation"] != nil:
			tok := body["continuation"].(string)
			from, _ := strconv.Atoi(strings.TrimPrefix(tok, "lib:"))
			to, next := from+pageSize, fmt.Sprintf("lib:%d", from+pageSize)
			if to >= libSize {
				to, next = libSize, ""
			}
			out = map[string]any{"onResponseReceivedActions": []any{map[string]any{"appendContinuationItemsAction": map[string]any{"continuationItems": page(from, to, next)}}}}
		case ep == "player" && str(body, "context", "client", "clientName") == "TVHTML5":
			id := body["videoId"].(string)
			sts, _ := get(body, "playbackContext", "contentPlaybackContext", "signatureTimestamp").(float64)
			tvPlayers = append(tvPlayers, strconv.FormatInt(int64(sts), 10))
			if !tvPremium {
				out = map[string]any{"playabilityStatus": map[string]any{"status": "OK"}, "streamingData": map[string]any{"adaptiveFormats": []any{}}}
				break
			}
			cipher := url.Values{"s": {premiumS}, "sp": {"sig"},
				"url": {fmt.Sprintf("%s/video/%s?expire=%d&itag=141&n=rYKKd90cGmViBQaX", srv.URL, id, time.Now().Add(6*time.Hour).Unix())}}
			out = map[string]any{"playabilityStatus": map[string]any{"status": "OK"}, "streamingData": map[string]any{"adaptiveFormats": []any{
				map[string]any{"itag": 141, "mimeType": "audio/mp4; codecs=\"mp4a.40.2\"", "bitrate": 260000, "contentLength": strconv.Itoa(songSize), "signatureCipher": cipher.Encode()}}}}
		case ep == "player":
			id := body["videoId"].(string)
			out = map[string]any{"playabilityStatus": map[string]any{"status": "OK"}, "streamingData": map[string]any{"adaptiveFormats": []any{
				map[string]any{"itag": 140, "mimeType": "audio/mp4; codecs=\"mp4a.40.2\"", "bitrate": 130000, "contentLength": strconv.Itoa(songSize),
					"url": fmt.Sprintf("%s/video/%s?expire=%d", srv.URL, id, time.Now().Add(6*time.Hour).Unix())}}}}
		case ep == "search":
			tr := ytTrack(9000)
			tr["musicResponsiveListItemRenderer"].(map[string]any)["menu"] = map[string]any{"menuRenderer": map[string]any{"items": []any{
				map[string]any{"toggleMenuServiceItemRenderer": map[string]any{"defaultIcon": map[string]any{"iconType": "BOOKMARK_BORDER"},
					"defaultServiceEndpoint": map[string]any{"feedbackEndpoint": map[string]any{"feedbackToken": "ADD9000"}},
					"toggledServiceEndpoint": map[string]any{"feedbackEndpoint": map[string]any{"feedbackToken": "REM9000"}}}}}}}
			out = map[string]any{"contents": map[string]any{"musicShelfRenderer": map[string]any{"contents": []any{tr}}}}
		case ep == "feedback":
			gotFeedback = append(gotFeedback, body["feedbackTokens"].([]any)[0].(string))
			out = map[string]any{"feedbackResponses": []any{map[string]any{"isProcessed": true}}}
		case ep == "browse" && body["browseId"] == "FEmusic_liked_playlists":
			two := func(id, t string) map[string]any {
				return map[string]any{"musicTwoRowItemRenderer": map[string]any{"title": map[string]any{"runs": []any{map[string]any{"text": t}}},
					"navigationEndpoint": map[string]any{"browseEndpoint": map[string]any{"browseId": id}}}}
			}
			items := []any{two("VLLM", "Liked Music"), two("VLPLroad", "Road Trip")}
			for _, n := range created {
				items = append(items, two("VLPL"+n, n))
			}
			out = map[string]any{"contents": map[string]any{"gridRenderer": map[string]any{"items": items}}}
		case ep == "playlist/create":
			created = append(created, body["title"].(string))
			out = map[string]any{"playlistId": "PL" + body["title"].(string)}
		case ep == "browse/edit_playlist":
			added = append(added, body["playlistId"].(string))
			out = map[string]any{"status": "STATUS_SUCCEEDED"}
		case ep == "like/like" || ep == "like/removelike":
			out = map[string]any{}
		case ep == "visitor_id":
			out = map[string]any{"responseContext": map[string]any{"visitorData": "V"}}
		default:
			t.Errorf("fake YouTube: %s %v", ep, body)
			w.WriteHeader(404)
			return
		}
		json.NewEncoder(w).Encode(out)
	}))
	t.Cleanup(srv.Close)
	return srv
}

type rig struct {
	t              *testing.T
	d              *daemon
	dir, card, tmp string
}

func newRig(t *testing.T, capsWords string) *rig {
	srv := fakeYT(t)
	apiBase = srv.URL
	t.Cleanup(func() { apiBase = "" })
	root := t.TempDir()
	r := &rig{t: t, card: filepath.Join(root, "card"), tmp: filepath.Join(root, "tmp")}
	r.dir = filepath.Join(r.card, ".ytmusic")
	os.MkdirAll(r.tmp, 0o755)
	os.MkdirAll(r.dir, 0o755)
	q2.Card = filepath.Join(root, "elsewhere") // not a mount point check on the test's card
	os.WriteFile(filepath.Join(r.tmp, "q2-addon.caps"), []byte(capsWords+"\n"), 0o644)
	r.d = newDaemon(r.dir, r.card, r.tmp)
	r.d.http = srv.Client()
	r.d.rebuildClient()
	t.Cleanup(r.d.loads.Wait) // else it writes library.json into the next test
	return r
}

func (r *rig) do(op string, args ...string) q2spot.Reply {
	return r.d.handle(q2spot.Request{ID: "1", Op: op, Args: args})
}

func (r *rig) signIn() {
	os.WriteFile(filepath.Join(r.dir, "cookies.txt"), []byte("# Netscape HTTP Cookie File\n.youtube.com\tTRUE\t/\tTRUE\t0\tSAPISID\tabc\n.youtube.com\tTRUE\t/\tTRUE\t0\tSID\tz\n"), 0o644)
	r.do("menu")
	if !r.d.signedIn() {
		r.t.Fatalf("not signed in: %q", r.d.signin.result())
	}
	if _, err := os.Stat(filepath.Join(r.dir, "cookies.txt")); err == nil {
		r.t.Error("cookies.txt left on the card")
	}
	for i := 0; i < 500; i++ {
		r.d.mu.Lock()
		done := !r.d.loading
		r.d.mu.Unlock()
		if done {
			// it is saved after that, in a moment
			if _, err := os.Stat(filepath.Join(r.dir, "library.json")); err == nil {
				return
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	r.t.Fatal("library never loaded")
}

func readQueue(t *testing.T, tmp string) (seq string, start int, ids []string, size int) {
	play, err := os.ReadFile(filepath.Join(tmp, "q2-ytmusic.play"))
	if err != nil {
		t.Fatal(err)
	}
	seq, path, _ := strings.Cut(string(play), " ")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
	if !strings.HasPrefix(lines[0], "#Q2URLS/1\tstart=") {
		t.Fatalf("header %q", lines[0])
	}
	start, _ = strconv.Atoi(strings.Split(strings.TrimPrefix(lines[0], "#Q2URLS/1\tstart="), "\t")[0])
	for _, l := range lines[1:] {
		f := strings.Split(l, "\t")
		if len(f) != 6 && len(f) != 8 {
			t.Fatalf("line %q has %d fields", l, len(f))
		}
		id := strings.TrimSuffix(strings.TrimPrefix(f[0], "http://127.0.0.1:2318/s/"), ".m4a")
		ids = append(ids, id)
		if len(f) == 8 && f[6] != id || f[4] != "http://127.0.0.1:2318/c/"+id {
			t.Fatalf("line %q", l)
		}
	}
	return seq, start, ids, len(b)
}

// TestShuffleLibraryOnRepeat: a 3,200-song library shuffles whole, played in chunks that fit
// the firmware's 256 KB, every song once a round, and a new shuffle once the round is over.
func TestShuffleLibraryOnRepeat(t *testing.T) {
	r := newRig(t, "urls now fav pages window progress library")
	r.signIn()
	menu := r.do("menu")
	if menu.Rows[0].Title != "Shuffle My Library" || !strings.HasPrefix(menu.Rows[0].Subtitle, "3200 songs") || menu.Rows[1].Kind != "search" {
		t.Fatalf("menu %+v", menu.Rows[:2])
	}
	if rep := r.do("shuffle", "lib 0"); !strings.Contains(rep.Message, "on repeat") {
		t.Fatalf("shuffle: %+v", rep)
	}
	for round := 1; round <= 2; round++ {
		seen := map[string]bool{}
		for chunks := 0; len(seen) < libSize; chunks++ {
			if chunks > 10 {
				t.Fatalf("round %d: %d songs after 10 chunks", round, len(seen))
			}
			seq, start, ids, size := readQueue(t, r.tmp)
			if size > 256<<10 {
				t.Fatalf("queue of %d bytes", size)
			}
			if start != 0 {
				t.Fatalf("chunk starts at %d", start)
			}
			for _, id := range ids {
				if seen[id] {
					t.Fatalf("round %d: %s twice", round, id)
				}
				seen[id] = true
			}
			// the chunk's last song ends: the player stops
			now := fmt.Sprintf("%s\t%d\tstopped\t200\t200", seq, len(ids)-1)
			os.WriteFile(filepath.Join(r.tmp, "q2-ytmusic.now"), []byte(now), 0o644)
			r.d.q.tick()
			r.d.q.mu.Lock()
			r.d.q.ended = time.Now().Add(-2 * time.Second)
			r.d.q.mu.Unlock()
			r.d.q.tick()
			if s2, _, _, _ := readQueue(t, r.tmp); s2 == seq {
				t.Fatal("no next chunk")
			}
		}
	}
	if r.d.q.rounds != 3 {
		t.Errorf("rounds %d", r.d.q.rounds)
	}
}

func TestPlayingNotChunkedWithoutNow(t *testing.T) {
	r := newRig(t, "urls")
	r.signIn()
	r.do("play", "lib 3000")
	_, start, ids, _ := readQueue(t, r.tmp)
	if ids[start] != vid(3000) {
		t.Fatalf("starts at %s", ids[start])
	}
	if start != 50 {
		t.Errorf("%d songs before it", start)
	}
}

func TestWindowedSongs(t *testing.T) {
	r := newRig(t, "urls pages window")
	r.signIn()
	p := r.do("songs")
	if p.Rows[0].URI != "shuffle" || p.Rows[1].URI != "inorder" || p.Rows[2].URI != "dlall" || p.Rows[3].Context != "lib 0" || p.Message != "pages" {
		t.Fatalf("first page %+v", p.Rows[:4])
	}
	// walk the first window as the firmware does, to its Next page row
	cursor, n := p.Cursor, len(p.Rows)-3
	var last q2spot.Row
	for cursor != "" {
		p = r.do("songs", cursor)
		n += len(p.Rows)
		last = p.Rows[len(p.Rows)-1]
		cursor = p.Cursor
	}
	if last.Kind != "page" || last.Context != strconv.Itoa(winRows) || n != winRows+1 {
		t.Fatalf("window end %+v after %d rows", last, n)
	}
	p = r.do("songs", last.Context)
	if p.Rows[0].Kind != "page" || p.Rows[0].URI != "prev" || p.Rows[1].Context != "lib "+strconv.Itoa(winRows) {
		t.Fatalf("second window %+v", p.Rows[:2])
	}
}

func TestRelayRanges(t *testing.T) {
	r := newRig(t, "urls")
	r.signIn()
	srv := httptest.NewServer(http.HandlerFunc(r.d.serveRelay))
	defer srv.Close()
	req, _ := http.NewRequest("GET", srv.URL+"/s/"+vid(7)+".m4a", nil)
	req.Header.Set("Range", "bytes=1000-2500000")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 206 || res.Header.Get("Content-Range") != fmt.Sprintf("bytes 1000-2500000/%d", songSize) || len(b) != 2499001 {
		t.Fatalf("%d %v %d bytes", res.StatusCode, res.Header, len(b))
	}
	for i := range b {
		if b[i] != songByte(int64(1000+i)) {
			t.Fatalf("byte %d wrong", 1000+i)
		}
	}
	res, _ = http.Get(srv.URL + "/s/" + vid(7) + ".m4a")
	n, _ := io.Copy(io.Discard, res.Body)
	if res.StatusCode != 200 || n != songSize || res.Header.Get("Content-Type") != "audio/mp4" {
		t.Fatalf("whole song: %d, %d bytes", res.StatusCode, n)
	}
	for _, bad := range []string{"/s/../etc.m4a", "/s/" + vid(7) + ".exe", "/x/" + vid(7)} {
		if res, _ := http.Get(srv.URL + bad); res.StatusCode != 404 {
			t.Errorf("%s: %d", bad, res.StatusCode)
		}
	}
}

func TestDownload(t *testing.T) {
	r := newRig(t, "urls library progress")
	r.signIn()
	fake := filepath.Join(t.TempDir(), "ffmpeg")
	// copies the first input to the output, the last argument, and records its arguments
	os.WriteFile(fake, []byte("#!/bin/sh\necho \"$@\" > \""+fake+".args\"\nin=\nprev=\nfor a; do [ \"$prev\" = -i ] && [ -z \"$in\" ] && in=$a; prev=$a; out=$a; done\ncp \"$in\" \"$out\"\n"), 0o755)
	ffmpegPath = fake
	defer func() { ffmpegPath = "/usr/bin/ffmpeg" }()
	go r.d.dl.run(r.d.stop)
	defer close(r.d.stop)
	if rep := r.do("dlone", "lib 5"); !strings.HasPrefix(rep.Message, "Downloading") {
		t.Fatal(rep)
	}
	want := filepath.Join(r.card, musicFolder, "Artist 5", "Album 5", "Song number 5 with a fairly long title for size.m4a")
	for i := 0; i < 300 && !exists(want); i++ {
		time.Sleep(20 * time.Millisecond)
	}
	b, err := os.ReadFile(want)
	if err != nil || len(b) != songSize || !bytes.Equal(b[:10], []byte{songByte(0), songByte(1), songByte(2), songByte(3), songByte(4), songByte(5), songByte(6), songByte(7), songByte(8), songByte(9)}) {
		t.Fatalf("downloaded %d bytes: %v", len(b), err)
	}
	args, _ := os.ReadFile(fake + ".args")
	if !strings.Contains(string(args), "title=Song number 5") || !strings.Contains(string(args), "artist=Artist 5") {
		t.Errorf("ffmpeg %s", args)
	}
	time.Sleep(100 * time.Millisecond)
	lib, _ := os.ReadFile(filepath.Join(r.tmp, "q2-ytmusic.library"))
	if !strings.Contains(string(lib), "\nscan\n") {
		t.Errorf("library request %q", lib)
	}
	if rep := r.do("dlone", "lib 5"); rep.Message != "Already on the card" {
		t.Errorf("again: %+v", rep)
	}
	if !strings.Contains(r.d.dl.summary(), "1 song on the card") {
		t.Errorf("summary %q", r.d.dl.summary())
	}
}

func TestHearts(t *testing.T) {
	r := newRig(t, "urls fav")
	r.signIn()
	os.WriteFile(filepath.Join(r.dir, "fav.log"), []byte("\nitem\t1\t"+vid(9)+"\nitem\t0\t"+vid(3210)+"\n"), 0o644)
	r.d.takeFavs()
	if !r.d.liked(vid(9)) || r.d.liked(vid(3210)) {
		t.Error("hearts not applied")
	}
	if _, err := os.Stat(filepath.Join(r.dir, "fav.log.taking")); err == nil {
		t.Error("fav.log.taking left")
	}
}

func TestListArgAndRange(t *testing.T) {
	for in, want := range map[string]string{"lib 3": "lib/3", "q:blink 182 4": "q:blink 182/4", "all 0": "all/0"} {
		k, i, ok := listArg(in)
		if !ok || k+"/"+strconv.Itoa(i) != want {
			t.Errorf("%q: %q %d %v", in, k, i, ok)
		}
	}
	if _, _, ok := listArg("lib"); ok {
		t.Error("no index")
	}
	for h, want := range map[string]string{"bytes=0-": "0-99", "bytes=10-20": "10-20", "bytes=-5": "95-99", "bytes=90-500": "90-99"} {
		s, e, ok := byteRange(h, 100)
		if !ok || fmt.Sprintf("%d-%d", s, e) != want {
			t.Errorf("%s: %d-%d", h, s, e)
		}
	}
	if _, _, ok := byteRange("bytes=100-", 100); ok {
		t.Error("range past the end")
	}
}

func TestSignedOutMenu(t *testing.T) {
	r := newRig(t, "urls")
	m := r.do("menu")
	if m.Rows[0].URI != "signin" {
		t.Fatalf("%+v", m.Rows)
	}
	if rep := r.do("songs"); rep.Status != q2spot.Login {
		t.Errorf("songs signed out: %+v", rep)
	}
}

func TestSongMenuLibraryAndPlaylists(t *testing.T) {
	gotFeedback, created, added = nil, nil, nil
	r := newRig(t, "urls now fav field")
	r.signIn()
	res := r.do("search", "found")
	song := res.Rows[3]
	if song.Position != "save" || song.Context != "q:found 0" {
		t.Fatalf("search row %+v", song)
	}
	if rep := r.do("save", song.Context); rep.Message != "Saved to your library" || len(gotFeedback) != 1 || gotFeedback[0] != "ADD9000" {
		t.Fatalf("save: %+v %v", rep, gotFeedback)
	}
	if s := r.do("search", "found").Rows[3].Subtitle; !strings.HasPrefix(s, "In your library") || r.d.lib.Songs[0].ID != vid(9000) {
		t.Errorf("after saving: %q, library starts with %s", s, r.d.lib.Songs[0].ID)
	}
	if rep := r.do("save", song.Context); rep.Message != "Already in your library" {
		t.Errorf("save twice: %+v", rep)
	}
	r.do("play", song.Context)
	page := r.do("npsong")
	if page.Rows[0].Title != "Song number 9000 with a fairly long title for size" || page.Rows[1].Title != "Remove from Library" {
		t.Fatalf("song page %+v", page.Rows)
	}
	if rep := r.do("lib", vid(9000)); rep.Message != "Removed from your library" || gotFeedback[1] != "REM9000" {
		t.Errorf("remove: %+v %v", rep, gotFeedback)
	}
	pls := r.do("playlists")
	if pls.Rows[0].Kind != "field" || pls.Rows[0].URI != "newpl" {
		t.Fatalf("playlists %+v", pls.Rows)
	}
	if rep := r.do("newpl", "Gym"); len(created) != 1 || rep.Rows[len(rep.Rows)-1].Title != "Gym" {
		t.Errorf("new playlist: %v %+v", created, rep.Rows)
	}
	add := r.do("addto", vid(9000))
	if add.Rows[0].Kind != "field" || add.Rows[0].Context != vid(9000) || add.Rows[1].Title != "Road Trip" {
		t.Fatalf("add to %+v", add.Rows)
	}
	if rep := r.do("addpl", add.Rows[1].Context); rep.Message != "Added to Road Trip" || added[0] != "PLroad" {
		t.Errorf("addpl %+v %v", rep, added)
	}
	if rep := r.do("newpl", vid(9000), "Night"); len(created) != 2 || rep.Rows[0].Kind != "field" {
		t.Errorf("new playlist with a song: %v %+v", created, rep)
	}
}

// TestPremiumAudio plays a song at 256 kbps: the TV client's scrambled URL solved by the real
// solver (QuickJS, serve.js and a compiled player from Q2YTM_SOLVER, as TestSolverQuickJS), and
// falls back to 128k when the account isn't Premium or the player is missing or wrong.
func TestPremiumAudio(t *testing.T) {
	solverDir := os.Getenv("Q2YTM_SOLVER")
	if solverDir == "" {
		t.Skip("Q2YTM_SOLVER not set")
	}
	tvPremium, tvPlayers, videoQueries = true, nil, nil
	defer func() { tvPremium = false }()
	r := newRig(t, "urls")
	r.signIn()
	if got := r.d.prem.status(); !strings.Contains(got, "Q2 Sync") {
		t.Errorf("no player yet: %q", got)
	}
	relay := httptest.NewServer(http.HandlerFunc(r.d.serveRelay))
	defer relay.Close()
	get128 := func(id string) {
		res, err := http.Get(relay.URL + "/s/" + id + ".m4a")
		if err != nil {
			t.Fatal(err)
		}
		io.Copy(io.Discard, res.Body)
		res.Body.Close()
	}
	// no player: 128k, the TV client never asked
	get128(vid(1))
	if len(tvPlayers) != 0 {
		t.Errorf("TV asked without a player: %v", tvPlayers)
	}
	// a player for another QuickJS: refused, 128k
	pdir := filepath.Join(r.dir, "player")
	os.MkdirAll(pdir, 0o755)
	copyTo := func(src, dst string) {
		b, err := os.ReadFile(src)
		if err != nil {
			t.Fatal(err)
		}
		os.WriteFile(dst, b, 0o755)
	}
	copyTo(filepath.Join(solverDir, "player.qbc"), filepath.Join(pdir, "player.qbc"))
	copyTo(filepath.Join(solverDir, "qjs"), filepath.Join(r.dir, "qjs"))
	copyTo(filepath.Join(solverDir, "serve.js"), filepath.Join(r.dir, "serve.js"))
	writePJ := func(qjs string) {
		os.WriteFile(filepath.Join(pdir, "player.json"), []byte(`{"id":"c271e571","variant":"tcl","sts":20740001,"made":"`+
			time.Now().UTC().Format(time.RFC3339)+`","qjs":"`+qjs+`","ejs":"0.9.0"}`), 0o644)
	}
	writePJ("quickjs-ng 0.1.0")
	if got := r.d.prem.status(); !strings.Contains(got, "made for quickjs-ng 0.1.0") {
		t.Errorf("wrong QuickJS: %q", got)
	}
	// the right player: 256k, the URL solved
	writePJ(qjsVersion)
	future := time.Now().Add(time.Second)
	os.Chtimes(filepath.Join(pdir, "player.json"), future, future)
	videoQueries = nil
	res, err := http.Get(relay.URL + "/s/" + vid(2) + ".m4a")
	if err != nil {
		t.Fatal(err)
	}
	n, _ := io.Copy(io.Discard, res.Body)
	res.Body.Close()
	if n != songSize || len(tvPlayers) == 0 || tvPlayers[len(tvPlayers)-1] != "20740001" {
		t.Fatalf("%d bytes, TV asked %v", n, tvPlayers)
	}
	q := videoQueries[0]
	if q.Get("itag") != "141" || q.Get("n") == "" || q.Get("n") == "rYKKd90cGmViBQaX" || len(q.Get("sig")) < 80 || q.Get("sig") == premiumS {
		t.Errorf("googlevideo got %v", q)
	}
	if got := r.d.prem.status(); !strings.HasPrefix(got, "256 kbps · player c271e571") {
		t.Errorf("status %q", got)
	}
	// not Premium: 128k, and the TV client isn't asked again for a while
	tvPremium = false
	asked := len(tvPlayers)
	get128(vid(3))
	if got := r.d.prem.status(); !strings.HasPrefix(got, "256 kbps") {
		t.Errorf("one song without it: %q", got)
	}
	for i := 4; i < 8; i++ {
		get128(vid(i))
	}
	if len(tvPlayers) != asked+notPremiumSongs || !strings.Contains(r.d.prem.status(), "Premium?") {
		t.Errorf("TV asked %d more times; status %q", len(tvPlayers)-asked, r.d.prem.status())
	}
	// signing in again tries again at once
	r.d.setAuth(r.d.au)
	if got := r.d.prem.status(); !strings.HasPrefix(got, "256 kbps") {
		t.Errorf("after a new sign-in: %q", got)
	}
	r.d.prem.stop()
}

// While the library loads each list counts its own songs: those in both aren't counted twice.
func TestLoadingCounts(t *testing.T) {
	r := newRig(t, "urls")
	r.signIn()
	r.d.mu.Lock()
	r.d.loading, r.d.loadLiked, r.d.loadN = true, true, 40
	r.d.mu.Unlock()
	rows := r.do("menu").Rows[4:] // after the shuffle, Search, Home and Explore
	if rows[0].Title != "Songs" || rows[0].Subtitle != "3200 songs" || rows[1].Subtitle != "Updating… 40" {
		t.Fatalf("Songs %q, Liked Songs %q", rows[0].Subtitle, rows[1].Subtitle)
	}
}

// cookies.txt (Q2 Sync's sign-in) stays on the card when the network fails, goes once YouTube
// answered, whether it took it or not.
func TestCookiesFileKeptWithoutNetwork(t *testing.T) {
	r := newRig(t, "urls")
	good := apiBase
	apiBase = "http://127.0.0.1:1" // nothing answers there
	r.d.rebuildClient()
	p := filepath.Join(r.dir, "cookies.txt")
	os.WriteFile(p, []byte("SAPISID=abc; SID=z"), 0o644)
	r.do("menu")
	if _, err := os.Stat(p); err != nil || r.d.signedIn() {
		t.Fatalf("cookies.txt gone without a network (%v)", err)
	}
	r.d.cardTry = time.Time{}
	refuse := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(401) }))
	defer refuse.Close()
	apiBase = refuse.URL
	r.do("menu")
	if _, err := os.Stat(p); err == nil {
		t.Fatal("cookies.txt that YouTube refused is still there")
	}
	apiBase = good
	r.signIn()
}
