package main

import (
	"context"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"q2-ytmusic/internal/yt"
)

// The relay, on the Q2's loopback only. Stock's Tidal player opens a URL queue's songs itself
// (hciplayer, through its ffmpeg) and the cover thread fetches covers with curl; neither can send
// the headers googlevideo wants or keep up with a stream URL that expires after six hours. So the
// queue names the relay, which resolves the song when it is asked (and again when YouTube refuses
// a URL), and fetches it in 1 MB ranges, which googlevideo serves at full speed.
//
//	GET or HEAD /s/<videoId>.m4a   AAC in MP4, with HTTP ranges for seeking
//	GET or HEAD /s/<videoId>.webm  Opus in WebM
//	GET or HEAD /s/<videoId>.aac   AAC as ADTS through the Q2's ffmpeg (Compatibility Mode, no seeking)
//	GET /c/<videoId>               the song's cover

const chunk = 1 << 20

func (d *daemon) startRelay() *http.Server {
	ln, err := net.Listen("tcp4", relayAddr)
	if err != nil {
		log.Printf("relay: %v", err)
		return nil
	}
	srv := &http.Server{Handler: http.HandlerFunc(d.serveRelay), ReadHeaderTimeout: 10 * time.Second}
	go srv.Serve(ln)
	return srv
}

func (d *daemon) serveRelay(w http.ResponseWriter, r *http.Request) {
	kind, name, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	id, ext, _ := strings.Cut(name, ".")
	if r.Method != "GET" && r.Method != "HEAD" || !yt.ValidID(id) {
		http.NotFound(w, r)
		return
	}
	switch {
	case kind == "c":
		d.serveCover(w, r, id)
	case kind == "s" && (ext == "m4a" || ext == "webm"):
		format := "m4a"
		if ext == "webm" {
			format = "opus"
		}
		d.serveSong(w, r, id, format)
	case kind == "s" && ext == "aac":
		d.serveADTS(w, r, id)
	default:
		http.NotFound(w, r)
	}
}

// byteRange reads a Range header "bytes=a-b", "bytes=a-" or "bytes=-n" against size.
func byteRange(h string, size int64) (start, end int64, ok bool) {
	spec, found := strings.CutPrefix(h, "bytes=")
	if !found || strings.Contains(spec, ",") {
		return 0, 0, false
	}
	a, b, _ := strings.Cut(strings.TrimSpace(spec), "-")
	switch {
	case a == "" && b != "":
		n, err := strconv.ParseInt(b, 10, 64)
		if err != nil || n <= 0 {
			return 0, 0, false
		}
		return max(0, size-n), size - 1, size > 0
	case a != "":
		s, err := strconv.ParseInt(a, 10, 64)
		if err != nil || s < 0 || s >= size {
			return 0, 0, false
		}
		e := size - 1
		if b != "" {
			if e, err = strconv.ParseInt(b, 10, 64); err != nil || e < s {
				return 0, 0, false
			}
			e = min(e, size-1)
		}
		return s, e, true
	}
	return 0, 0, false
}

// streamSize is the stream's length, asking googlevideo for its first byte when the player API
// didn't say.
func (d *daemon) streamSize(ctx context.Context, c *yt.Client, st yt.Stream) (int64, error) {
	if st.Size > 0 {
		return st.Size, nil
	}
	res, err := c.Fetch(ctx, st, 0, 0)
	if err != nil {
		return 0, err
	}
	res.Body.Close()
	cr := res.Header.Get("Content-Range") // bytes 0-0/123456
	if i := strings.LastIndexByte(cr, '/'); i >= 0 {
		if n, err := strconv.ParseInt(cr[i+1:], 10, 64); err == nil {
			return n, nil
		}
	}
	return 0, errors.New("no stream length")
}

func (d *daemon) serveSong(w http.ResponseWriter, r *http.Request, id, format string) {
	ctx := r.Context()
	c, streams := d.yt()
	st, err := streams.Get(ctx, id, format)
	if err != nil {
		log.Printf("relay %s: %v", id, err)
		http.Error(w, "unavailable", http.StatusBadGateway)
		return
	}
	size, err := d.streamSize(ctx, c, st)
	if err != nil {
		streams.Forget(id)
		log.Printf("relay %s: %v", id, err)
		http.Error(w, "unavailable", http.StatusBadGateway)
		return
	}
	start, end := int64(0), size-1
	status := http.StatusOK
	if h := r.Header.Get("Range"); h != "" {
		var ok bool
		if start, end, ok = byteRange(h, size); !ok {
			w.Header().Set("Content-Range", "bytes */"+strconv.FormatInt(size, 10))
			http.Error(w, "bad range", http.StatusRequestedRangeNotSatisfiable)
			return
		}
		status = http.StatusPartialContent
		w.Header().Set("Content-Range", "bytes "+strconv.FormatInt(start, 10)+"-"+strconv.FormatInt(end, 10)+"/"+strconv.FormatInt(size, 10))
	}
	mime, _, _ := strings.Cut(st.Mime, ";")
	w.Header().Set("Content-Type", mime)
	w.Header().Set("Accept-Ranges", "bytes")
	w.Header().Set("Content-Length", strconv.FormatInt(end-start+1, 10))
	w.WriteHeader(status)
	if r.Method == "HEAD" {
		return
	}
	retried := false
	for pos := start; pos <= end; {
		res, err := c.Fetch(ctx, st, pos, min(pos+chunk-1, end))
		var ae *yt.APIError
		if err != nil && !retried && errors.As(err, &ae) && (ae.HTTP == 403 || ae.HTTP == 410) {
			// the URL was refused: resolve again, once, and go on from where it stopped
			retried = true
			streams.Forget(id)
			if st, err = streams.Get(ctx, id, format); err == nil {
				continue
			}
		}
		if err != nil {
			if ctx.Err() == nil {
				log.Printf("relay %s at %d: %v", id, pos, err)
			}
			return
		}
		n, err := io.Copy(w, res.Body)
		res.Body.Close()
		pos += n
		if err != nil {
			return // the player hung up: a seek, the next song
		}
		if n == 0 {
			log.Printf("relay %s: empty range at %d", id, pos)
			return
		}
	}
}

// ffmpegPath is the Q2's ffmpeg (Q2 Pod's FFmpeg 4.2.11).
var ffmpegPath = "/usr/bin/ffmpeg"

func haveFFmpeg() bool { _, err := os.Stat(ffmpegPath); return err == nil }

// serveADTS is the song's AAC repackaged as ADTS by the Q2's ffmpeg: a plain stream any player
// takes, for a firmware whose player won't open YouTube's fragmented MP4.
func (d *daemon) serveADTS(w http.ResponseWriter, r *http.Request, id string) {
	if !haveFFmpeg() {
		http.Error(w, "no ffmpeg", http.StatusNotImplemented)
		return
	}
	w.Header().Set("Content-Type", "audio/aac")
	if r.Method == "HEAD" {
		w.WriteHeader(http.StatusOK)
		return
	}
	cmd := exec.CommandContext(r.Context(), ffmpegPath, "-nostdin", "-loglevel", "error",
		"-i", "http://"+relayAddr+"/s/"+id+".m4a", "-vn", "-c:a", "copy", "-f", "adts", "pipe:1")
	cmd.Stdout = w
	var stderr strings.Builder
	cmd.Stderr = &stderr
	w.WriteHeader(http.StatusOK)
	if err := cmd.Run(); err != nil && r.Context().Err() == nil {
		log.Printf("relay %s adts: %v %s", id, err, strings.TrimSpace(stderr.String()))
	}
}

// serveCover is the song's cover at 544 px for Now Playing, the thumbnail the list had, or
// YouTube's frame of the video.
func (d *daemon) serveCover(w http.ResponseWriter, r *http.Request, id string) {
	u := yt.CoverURL(d.q.thumb(id), 544)
	if u == "" {
		u = "https://i.ytimg.com/vi/" + id + "/hqdefault.jpg"
	}
	req, err := http.NewRequestWithContext(r.Context(), "GET", u, nil)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	res, err := d.http.Do(req)
	if err != nil {
		http.Error(w, "unavailable", http.StatusBadGateway)
		return
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		http.Error(w, "unavailable", http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	if res.ContentLength > 0 {
		w.Header().Set("Content-Length", strconv.FormatInt(res.ContentLength, 10))
	}
	if r.Method == "GET" {
		io.Copy(w, io.LimitReader(res.Body, 2<<20))
	}
}
