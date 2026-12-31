package main

import (
	"bytes"
	"context"
	"errors"
	"log"
	"strings"
	"sync"
	"time"

	"q2-ytmusic/internal/yt"
)

// Songs made ready. To start a song the relay needs its stream (YouTube's player API, and for 256 kbps
// the solver) and its first range, from a server it has mostly never talked to: seconds on the Q2.
// So the songs after the one playing are made ready while it plays (queue.go), and Next, pressed
// several times, finds them in memory.
//
// The player hangs up on a song as soon as Next is pressed. A start under way is not cut short for
// that: it would throw away the connection, and stop the solver while it loads, so that skipping
// quickly began everything again at each song. Instead at most startsMax run at a time, and one
// that is still waiting its turn when its song is skipped is dropped.

const (
	readyAhead   = 5         // the songs after the one playing that are made ready, 128 KB each
	nextRange    = 640 << 10 // of the very next song: 20 s of 256 kbps, more than a player fills before it sounds
	startsMax    = 2
	startTimeout = 60 * time.Second
	calm         = 2 * time.Second // after the player's last request, before the next songs are made ready
	slowStart    = 3 * time.Second // a start the card's log tells of
)

// offlineWait is how long a song the player asked for waits for a network that is gone: the player
// gives up on an answer after 6 s, and goes on to the next song when it gets a refusal.
const offlineWait = 5 * time.Second

var offlineAgain = 2 * time.Second // between two tries at the songs ahead without a network

// outage is the network gone, for the card's log: one line when it goes and one when it is back.
type outage struct {
	mu    sync.Mutex
	since time.Time
}

func (d *daemon) noteNetwork(err error) {
	d.out.mu.Lock()
	defer d.out.mu.Unlock()
	switch {
	case yt.Offline(err) && d.out.since.IsZero():
		d.out.since = time.Now()
		d.cardLog("no network: %s", plain(err))
	case err == nil && !d.out.since.IsZero():
		d.cardLog("network back after %.0f s", time.Since(d.out.since).Seconds())
		d.out.since = time.Time{}
	}
}

// head is a song ready to start: its stream and first range.
type head struct {
	st   yt.Stream
	size int64
	data []byte
	made time.Time
}

type starting struct {
	done   chan struct{}
	h      head
	err    error
	wanted int  // the requests waiting for it
	begun  bool // it had its turn: it runs to its end, wanted or not
	drop   context.CancelFunc
}

type heads struct {
	d     *daemon
	slots chan struct{}

	mu      sync.Mutex
	kept    map[string]head      // by "<id>/<format>"
	under   map[string]*starting // the starts under way or waiting their turn
	waiting int                  // the player's requests waiting for a start
}

func newHeads(d *daemon) *heads {
	return &heads{d: d, slots: make(chan struct{}, startsMax), kept: map[string]head{}, under: map[string]*starting{}}
}

// good is the head kept for the song, while its stream is the one in use.
func (h *heads) good(id, format string) (head, bool) {
	_, streams := h.d.yt()
	st, ok := streams.Cached(id, format)
	h.mu.Lock()
	defer h.mu.Unlock()
	k, have := h.kept[id+"/"+format]
	if !have || !ok || st.Itag != k.st.Itag || st.Size > 0 && st.Size != k.size {
		return head{}, false
	}
	k.st = st // its URL may be a newer one
	return k, true
}

// get is the song's head, made now if it isn't ready. player is whether the player waits for it: its
// requests go before the songs being made ready, and wait offlineWait for a network that is gone.
func (h *heads) get(ctx context.Context, id, format string, player bool) (head, error) {
	till := time.Now().Add(offlineWait)
	for {
		k, err := h.once(ctx, id, format, player)
		if !player || !yt.Offline(err) || time.Until(till) < 300*time.Millisecond {
			return k, err
		}
		select {
		case <-time.After(300 * time.Millisecond):
		case <-ctx.Done():
			return head{}, ctx.Err()
		}
	}
}

func (h *heads) once(ctx context.Context, id, format string, player bool) (head, error) {
	if k, ok := h.good(id, format); ok {
		return k, nil
	}
	key := id + "/" + format
	h.mu.Lock()
	s := h.under[key]
	if s == nil {
		s = &starting{done: make(chan struct{})}
		var turn context.Context
		turn, s.drop = context.WithCancel(context.Background())
		h.under[key] = s
		go h.run(turn, s, id, format)
	}
	s.wanted++
	if player {
		h.waiting++
	}
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		if player {
			h.waiting--
		}
		if s.wanted--; s.wanted == 0 && !s.begun {
			s.drop()
			if h.under[key] == s {
				delete(h.under, key)
			}
		}
	}()
	select {
	case <-s.done:
		return s.h, s.err
	case <-ctx.Done():
		return head{}, ctx.Err()
	}
}

func (h *heads) run(turn context.Context, s *starting, id, format string) {
	defer s.drop()
	select {
	case h.slots <- struct{}{}:
	case <-turn.Done():
		return // skipped before its turn: nobody waits for it
	}
	defer func() { <-h.slots }()
	h.mu.Lock()
	if turn.Err() != nil {
		h.mu.Unlock()
		return
	}
	s.begun = true
	h.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), startTimeout)
	defer cancel()
	s.h, s.err = h.make(ctx, id, format)
	h.mu.Lock()
	key := id + "/" + format
	delete(h.under, key)
	if s.err == nil {
		if len(h.kept) >= 2*readyAhead { // songs asked for outside a queue
			for k := range h.kept {
				delete(h.kept, k)
				break
			}
		}
		h.kept[key] = s.h
	}
	h.mu.Unlock()
	close(s.done)
}

// make resolves the song and fetches its first range. A 256 kbps URL that YouTube won't serve becomes
// the 128 kbps stream here, before the player has been told a length.
func (h *heads) make(ctx context.Context, id, format string) (head, error) {
	d := h.d
	c, streams := d.yt()
	began := time.Now()
	fail := func(err error) (head, error) {
		streams.Forget(id)
		log.Printf("relay %s: %v", id, err)
		if yt.Offline(err) {
			d.noteNetwork(err)
			c.HTTP.CloseIdleConnections() // of a Wi-Fi that is gone: dead when it is back
			return head{}, err
		}
		d.cardLog("song %s didn't start: %s", id, plain(err))
		return head{}, err
	}
	st, err := streams.Get(ctx, id, format)
	if err != nil {
		return fail(err)
	}
	resolved := time.Since(began)
	var buf bytes.Buffer
	fetch := func() (size int64, err error) {
		if size, err = d.streamSize(ctx, c, st); err != nil {
			return 0, err
		}
		buf.Reset()
		_, err = d.fetchRange(ctx, &st, size, id, format, 0, min(firstRange, size)-1, func(p []byte) {
			buf.Write(p)
			d.pause(ctx, len(p), h.wantedNow()) // for later: gently, as the rest of a song (ahead.go)
		})
		return size, err
	}
	size, err := fetch()
	if err != nil && ctx.Err() == nil && (st.Itag == yt.PremiumItag || errors.Is(err, errChanged)) {
		log.Printf("relay %s: 256k refused (%v), playing 128k", id, err)
		d.cardLog("song %s: no 256 kbps stream (%s), playing 128 kbps", id, plain(err))
		if st, err = c.Resolve(ctx, id, format); err == nil {
			streams.Put(id, format, st)
			size, err = fetch()
		}
	}
	if err != nil {
		return fail(err)
	}
	d.noteNetwork(nil)
	if took := time.Since(began); took > slowStart && h.wantedNow() {
		d.cardLog("slow start: song %s took %.1f s, %.1f of them for its address (%s, itag %d); %d MB of memory free", id,
			took.Seconds(), resolved.Seconds(), st.Client, st.Itag, memFree())
	}
	return head{st, size, buf.Bytes(), time.Now()}, nil
}

// more takes a ready song's head to nextRange. Whether it is there, or can't be had now.
func (h *heads) more(ctx context.Context, id, format string) error {
	k, ok := h.good(id, format)
	if !ok {
		return nil
	}
	pos, end := int64(len(k.data)), min(nextRange, k.size)
	if pos >= end {
		return nil
	}
	data := append(make([]byte, 0, end), k.data...) // the old one may be on its way to the player
	for pos < end {
		n, err := h.d.fetchRange(ctx, &k.st, k.size, id, format, pos, end-1, func(p []byte) {
			data = append(data, p...)
			h.d.pause(ctx, len(p), false)
		})
		if err != nil {
			return err
		}
		pos += n
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if old, ok := h.kept[id+"/"+format]; ok && old.st.Itag == k.st.Itag && old.size == k.size {
		k.data = data
		h.kept[id+"/"+format] = k
	}
	return nil
}

// pause waits as long as n bytes take at the pace of ahead.go, low while the player waits for them.
func (d *daemon) pause(ctx context.Context, n int, low bool) {
	wait := d.pacing(n, 0, low)
	if wait <= 0 {
		return
	}
	select {
	case <-time.After(wait):
	case <-ctx.Done():
	}
}

// wantedNow is whether the player waits for a song to start.
func (h *heads) wantedNow() bool { h.mu.Lock(); defer h.mu.Unlock(); return h.waiting > 0 }

// keep drops the heads of other songs than ids, and their streams at 128 kbps: played again, each has
// another chance of 256. A song near keeps its stream: the player may have some of it already.
func (h *heads) keep(ids map[string]bool) {
	if h.d.settings().premiumOn() {
		_, streams := h.d.yt()
		streams.ForgetOthers(yt.PremiumItag, ids)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for k := range h.kept {
		if id, _, _ := strings.Cut(k, "/"); !ids[id] {
			delete(h.kept, k)
		}
	}
}

// again drops a ready song that isn't at 256 kbps and was made before t, for it to be made again, and
// says whether it did. Not for a song the player has asked for: the rest of it would be another file.
func (h *heads) again(id, format string, t time.Time) bool {
	h.mu.Lock()
	key := id + "/" + format
	k, ok := h.kept[key]
	ok = ok && k.st.Itag != yt.PremiumItag && k.made.Before(t)
	if ok {
		delete(h.kept, key)
	}
	h.mu.Unlock()
	if ok {
		_, streams := h.d.yt()
		streams.Forget(id)
	}
	return ok
}

// getReady makes the queue's next songs ready, one at a time, whenever the player asks for a song.
func (d *daemon) getReady(stop chan struct{}) {
	for {
		select {
		case <-stop:
			return
		case <-d.q.moved:
		}
		for d.settle(stop) {
			id, format, begun, ok := d.q.nextToReady()
			if !ok {
				break
			}
			ctx, cancel := context.WithTimeout(context.Background(), startTimeout)
			var err error
			if begun {
				err = d.heads.more(ctx, id, format)
			} else {
				_, err = d.heads.get(ctx, id, format, false)
			}
			cancel()
			if yt.Offline(err) {
				select {
				case <-stop:
					return
				case <-time.After(offlineAgain):
				}
				continue // the same song again: it is no fault of its own
			}
			if err != nil {
				d.q.notReady(id)
			}
		}
	}
}

// settle waits until the song playing has plenty of itself in memory, or all that is left, and the
// player has asked for nothing for a moment: Wi-Fi and the CPU are its own until then, above all
// after a seek, when it has nothing left to play. False when the app stops.
func (d *daemon) settle(stop chan struct{}) bool {
	for {
		quiet := time.Since(time.UnixMilli(d.asked.Load())) > calm
		if !d.heads.wantedNow() && (relaying.Load() == 0 || quiet && (d.whole.Load() || d.ahead.Load() >= 2*aheadLow)) {
			return true
		}
		select {
		case <-stop:
			return false
		case <-time.After(100 * time.Millisecond):
		}
	}
}
