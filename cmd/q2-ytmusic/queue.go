package main

import (
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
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

	at     int                  // the song the player asked for last, in all
	next   []yt.Track           // the next round, once its first songs are being made ready
	failed map[string]time.Time // songs that couldn't be made ready, not tried again at once
	moved  chan struct{}        // told when at changes (getReady)
}

func (q *queuer) urlsFile() string { return filepath.Join(q.d.tmp, "q2-"+appID+".urls") }
func (q *queuer) playFile() string { return filepath.Join(q.d.tmp, "q2-"+appID+".play") }
func (q *queuer) nowFile() string  { return filepath.Join(q.d.tmp, "q2-"+appID+".now") }

// start plays tracks from index from; with repeat (a shuffle) it never ends: each round is a
// new shuffle of all of them.
func (q *queuer) start(tracks []yt.Track, from int, repeat bool) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.all, q.repeat, q.rounds, q.from, q.next = tracks, repeat, 1, from, nil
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
	q.lo, q.hi, q.at = lo, hi, from
	tell(q.moved)               // the song it starts at is made ready before the firmware asks for it
	os.RemoveAll(q.lyricsDir()) // the last queue's, by their places in it
	q.leave("")
	tell(q.d.lyrics.moved)
	q.chunked = (hi < len(q.all) || q.repeat) && c.Now
	q.ended = time.Time{}
	q.saveThumbs()
	if err := q2.WriteFile(q.playFile(), []byte(q.seq+" "+q.urlsFile())); err != nil {
		return err
	}
	log.Printf("queue: songs %d-%d of %d, from %d", lo, hi, len(q.all), from)
	return nil
}

// asked notes that the player wants a song of the queue: the ones after it are to be made ready.
func (q *queuer) asked(id string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for i := range q.all[q.lo:q.hi] { // from the last one on, then those before it
		k := q.lo + (q.at-q.lo+i)%(q.hi-q.lo)
		if q.all[k].ID == id {
			q.at = k
			break
		}
	}
	tell(q.moved)
	tell(q.d.lyrics.moved)
}

// upcoming is the song at i of the queue, going on into the next round of a shuffle.
func (q *queuer) upcoming(i int) (yt.Track, bool) {
	if i < 0 {
		return yt.Track{}, false
	}
	if i < len(q.all) {
		return q.all[i], true
	}
	if !q.repeat || len(q.all) == 0 {
		return yt.Track{}, false
	}
	if q.next == nil {
		q.next = shuffled(q.all)
		if n := len(q.next); n > 1 && q.next[0].ID == q.all[n-1].ID { // never the same song twice in a row
			j := 1 + int(randN(uint64(n-1)))
			q.next[0], q.next[j] = q.next[j], q.next[0]
		}
	}
	if i -= len(q.all); i < len(q.next) {
		return q.next[i], true
	}
	return yt.Track{}, false
}

// nextToReady is the first song from the one playing on that isn't ready or, once all are, the very
// next one (begun) while more of it is wanted. Then come those that got 128 kbps before 256 worked
// again, one at a time so that the others stay ready. It drops the ready ones the player has left behind,
// all but the last (Previous).
func (q *queuer) nextToReady() (id, format string, begun, ok bool) {
	format = q.d.settings().streamFormat()
	q.mu.Lock()
	var ids []string
	after, _ := q.upcoming(q.at + 1)
	near := map[string]bool{}
	for i := q.at - 1; i <= q.at+readyAhead; i++ {
		t, ok := q.upcoming(i)
		if !ok {
			continue
		}
		near[t.ID] = true
		if i >= q.at && time.Since(q.failed[t.ID]) > time.Minute {
			ids = append(ids, t.ID)
		}
	}
	q.mu.Unlock()
	q.d.heads.keep(near)
	for _, id := range ids {
		if _, ready := q.d.heads.good(id, format); !ready {
			return id, format, false, true
		}
	}
	if slices.Contains(ids, after.ID) {
		if h, ok := q.d.heads.good(after.ID, format); ok && int64(len(h.data)) < min(nextRange, h.size) {
			return after.ID, format, true, true
		}
	}
	if id, ok := q.at128(format); ok {
		return id, format, false, true
	}
	return "", "", false, false
}

// at128 drops the first song ahead that was made ready at 128 kbps before 256 worked again, for it to
// be made again. Under q.mu, so that the player can't ask for it meanwhile (asked).
func (q *queuer) at128(format string) (string, bool) {
	t := q.d.prem.back()
	q.mu.Lock()
	defer q.mu.Unlock()
	had := map[string]bool{} // what the player has or had just now
	for i := q.at - 1; i <= q.at; i++ {
		if s, ok := q.upcoming(i); ok {
			had[s.ID] = true
		}
	}
	for i := q.at + 1; i <= q.at+readyAhead; i++ {
		s, ok := q.upcoming(i)
		if ok && !had[s.ID] && time.Since(q.failed[s.ID]) > time.Minute && q.d.heads.again(s.ID, format, t) {
			return s.ID, true
		}
	}
	return "", false
}

func (q *queuer) notReady(id string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.failed == nil || len(q.failed) > 100 {
		q.failed = map[string]time.Time{}
	}
	q.failed[id] = time.Now()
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

// tick follows .now: once a chunked queue's last song has stopped, the next chunk plays.
func (q *queuer) tick() {
	q.mu.Lock()
	defer q.mu.Unlock()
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
			q.upcoming(len(q.all)) // shuffles it, unless its first songs are ready already
			q.all, q.next = q.next, nil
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
