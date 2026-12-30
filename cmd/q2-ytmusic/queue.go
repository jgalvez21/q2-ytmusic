package main

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"q2-ytmusic/internal/q2"
	"q2-ytmusic/internal/yt"
)

// URL queues (q2-pod's docs/internals.md, "Stream mode: URL queues"): the app writes the songs'
// relay URLs to /tmp/q2-ytmusic.urls and names it in .play, and stock's Tidal player plays them,
// asking the relay (relay.go) for each. The firmware reads at most 256 KB and 5,000 songs of a
// queue, so a long one (a whole library shuffled) is played in chunks: with the firmware's "now"
// the app hears which song plays, and when the chunk's last song has ended it starts the next.

const (
	urlsMax   = 250 << 10 // under the firmware's 256 KB (AU_MAX)
	urlsSongs = 5000      // AU_SONGS
)

// shuffled is a uniformly random order of t (Fisher–Yates over crypto/rand): every song once
// before any song again, the whole list, not a window of it.
func shuffled(t []yt.Track) []yt.Track {
	out := append([]yt.Track(nil), t...)
	for i := len(out) - 1; i > 0; i-- {
		j := int(randN(uint64(i + 1)))
		out[i], out[j] = out[j], out[i]
	}
	return out
}

func randN(n uint64) uint64 {
	// rejection sampling, so no index is likelier than another
	limit := ^uint64(0) - ^uint64(0)%n
	var b [8]byte
	for {
		rand.Read(b[:])
		if v := binary.LittleEndian.Uint64(b[:]); v < limit {
			return v % n
		}
	}
}

// field is s as one queue field: no tabs or line breaks, at most n bytes.
func field(s string, n int) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, s)
	if len(s) > n {
		s = strings.ToValidUTF8(s[:n], "")
	}
	return s
}

type queuer struct {
	d *daemon

	mu      sync.Mutex
	all     []yt.Track // the whole queue
	lo, hi  int        // the chunk the firmware has: all[lo:hi]
	seq     string
	chunked bool // the queue is longer than one chunk, or repeats: follow .now to go on
	repeat  bool // a shuffle: when every song has played, shuffle them all again and go on
	rounds  int
	from    int // the song pressed, for the song menu without .now
	thumbs  map[string]string
	ended   time.Time // when the chunk's last song was seen to stop
	fetched string    // the song whose stream was last fetched ahead
}

func (q *queuer) urlsFile() string { return filepath.Join(q.d.tmp, "q2-"+appID+".urls") }
func (q *queuer) playFile() string { return filepath.Join(q.d.tmp, "q2-"+appID+".play") }
func (q *queuer) nowFile() string  { return filepath.Join(q.d.tmp, "q2-"+appID+".now") }

// start plays tracks from index from; with repeat (a shuffle) it never ends: each round is a
// new shuffle of all of them.
func (q *queuer) start(tracks []yt.Track, from int, repeat bool) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.all, q.repeat, q.rounds, q.from = tracks, repeat, 1, from
	q.thumbs = make(map[string]string, len(tracks))
	for _, t := range tracks {
		if t.Thumb != "" {
			q.thumbs[t.ID] = t.Thumb
		}
	}
	// a few songs before it too, so Previous works from the first
	return q.writeChunk(max(0, from-50), from)
}

// writeChunk hands the firmware all[lo:…] as a queue that starts at index from.
func (q *queuer) writeChunk(lo, from int) error {
	c := q.d.caps()
	s := q.d.settings()
	ext := "m4a"
	if s.Compat {
		ext = "aac"
	} else if s.Format == "opus" {
		ext = "webm"
	}
	header := "#Q2URLS/1\tstart=" + strconv.Itoa(from-lo)
	if c.Now {
		header += "\tnow=1"
	}
	var b strings.Builder
	b.WriteString(header + "\n")
	hi := lo
	for ; hi < len(q.all) && hi-lo < urlsSongs; hi++ {
		t := q.all[hi]
		line := fmt.Sprintf("http://%s/s/%s.%s\t%s\t%s\t%s\thttp://%s/c/%s\t%d", relayAddr, t.ID, ext,
			field(t.Title, 120), field(t.Artist, 80), field(t.Album, 80), relayAddr, t.ID, t.Seconds)
		if c.Fav {
			fav := "0"
			if q.d.liked(t.ID) {
				fav = "1"
			}
			line += "\t" + t.ID + "\t" + fav
		}
		if b.Len()+len(line)+1 > urlsMax {
			break
		}
		b.WriteString(line + "\n")
	}
	if hi <= from { // a song past what fits: start the chunk at it
		if lo == from {
			return fmt.Errorf("the queue doesn't fit")
		}
		return q.writeChunk(from, from)
	}
	if err := q2.WriteFile(q.urlsFile(), []byte(b.String())); err != nil {
		return err
	}
	q.seq = strconv.FormatInt(time.Now().UnixNano(), 10)
	q.lo, q.hi = lo, hi
	q.chunked = (hi < len(q.all) || q.repeat) && c.Now
	q.ended = time.Time{}
	q.saveThumbs()
	if err := q2.WriteFile(q.playFile(), []byte(q.seq+" "+q.urlsFile())); err != nil {
		return err
	}
	log.Printf("queue: songs %d-%d of %d, from %d", lo, hi, len(q.all), from)
	return nil
}

// prefetch resolves the song after the one playing, once per song. Called with q.mu held.
func (q *queuer) prefetch() {
	b, err := os.ReadFile(q.nowFile())
	if err != nil {
		return
	}
	f := strings.Split(strings.TrimSpace(string(b)), "\t")
	if len(f) < 3 || f[0] != q.seq || f[2] != "playing" {
		return
	}
	n, err := strconv.Atoi(f[1])
	if err != nil {
		return
	}
	i := q.lo + n + 1
	if i >= q.hi || i >= len(q.all) {
		return
	}
	id := q.all[i].ID
	if id == q.fetched {
		return
	}
	q.fetched = id
	s := q.d.settings()
	format := "m4a"
	if s.Format == "opus" && !s.Compat {
		format = "opus"
	}
	_, streams := q.d.yt()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if _, err := streams.Get(ctx, id, format); err != nil {
			log.Printf("prefetch %s: %v", id, err)
		}
	}()
}

// thumbs of the queue playing, in /tmp so the relay finds the covers after a restart (wake).
func (q *queuer) saveThumbs() {
	var b strings.Builder
	for _, t := range q.all[q.lo:q.hi] {
		if th := q.thumbs[t.ID]; th != "" {
			b.WriteString(t.ID + "\t" + th + "\n")
		}
	}
	q2.WriteFile(filepath.Join(q.d.tmp, "q2-"+appID+".thumbs"), []byte(b.String()))
}

// thumb is a queued song's thumbnail, "" for one the app doesn't know.
func (q *queuer) thumb(id string) string {
	q.mu.Lock()
	th, ok := q.thumbs[id]
	q.mu.Unlock()
	if ok {
		return th
	}
	b, _ := os.ReadFile(filepath.Join(q.d.tmp, "q2-"+appID+".thumbs"))
	for _, line := range strings.Split(string(b), "\n") {
		if k, v, ok := strings.Cut(line, "\t"); ok && k == id {
			return v
		}
	}
	return ""
}

// tick follows .now: it gets the next song's stream ready while one plays (so it starts at once,
// its 256 kbps challenges already solved), and once a chunked queue's last song has stopped, the
// next chunk plays.
func (q *queuer) tick() {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.prefetch()
	q.d.checkPace(q.nowFile(), q.seq, time.Now())
	if !q.chunked {
		return
	}
	b, err := os.ReadFile(q.nowFile())
	if err != nil {
		return
	}
	f := strings.Split(strings.TrimSpace(string(b)), "\t")
	if len(f) < 3 || f[0] != q.seq {
		return
	}
	n, err := strconv.Atoi(f[1])
	if err != nil {
		return
	}
	last := q.hi - q.lo - 1
	switch {
	case f[2] == "stopped" && n == last:
		if q.ended.IsZero() {
			q.ended = time.Now()
			return
		}
		if time.Since(q.ended) < time.Second {
			return
		}
		if q.hi >= len(q.all) { // the round is over: shuffle again
			if !q.repeat {
				q.chunked = false
				return
			}
			lastID := q.all[len(q.all)-1].ID
			q.all = shuffled(q.all)
			if len(q.all) > 1 && q.all[0].ID == lastID { // never the same song twice in a row
				j := 1 + int(randN(uint64(len(q.all)-1)))
				q.all[0], q.all[j] = q.all[j], q.all[0]
			}
			q.rounds++
			log.Printf("queue: round %d", q.rounds)
		}
		next := q.hi
		if next >= len(q.all) {
			next = 0
		}
		if err := q.writeChunk(next, next); err != nil {
			log.Printf("queue: next chunk: %v", err)
			q.chunked = false
		}
	default:
		q.ended = time.Time{}
	}
}
