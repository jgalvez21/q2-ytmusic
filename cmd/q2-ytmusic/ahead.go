package main

import (
	"context"
	"fmt"
	"io"
	"log"
	"sync"
	"time"

	"q2-ytmusic/internal/yt"
)

// Reading ahead. The Q2's Wi-Fi and Bluetooth are one radio (RTL8733BS), so with Bluetooth
// headphones Wi-Fi may be slow or go quiet, and a burst of Wi-Fi may leave the headphones without
// sound. So the relay keeps up to aheadMax of the song in memory, passes on what has come without
// waiting for the rest, and once it has aheadLow it takes the song at a gentle pace, not at full speed.

const (
	aheadMax = 1536 << 10 // 48 s of 256 kbps
	aheadLow = 256 << 10  // 8 s of 256 kbps: below it, as fast as it comes
)

var gentle int64 = 4 // times the song's own bitrate, above aheadLow

// ahead is the part of a song that has come and the player hasn't taken.
type ahead struct {
	mu         sync.Mutex
	parts      [][]byte
	n          int64
	err        error         // why no more comes: io.EOF at the song's end
	more, room chan struct{} // told of a part added, a part taken
}

func newAhead(first []byte) *ahead {
	a := &ahead{more: make(chan struct{}, 1), room: make(chan struct{}, 1)}
	a.add(first)
	return a
}

func tell(c chan struct{}) {
	select {
	case c <- struct{}{}:
	default:
	}
}

// add takes p as it is: it must not change afterwards.
func (a *ahead) add(p []byte) {
	if len(p) == 0 {
		return
	}
	a.mu.Lock()
	a.parts = append(a.parts, p)
	a.n += int64(len(p))
	a.mu.Unlock()
	tell(a.more)
}

func (a *ahead) end(err error) {
	a.mu.Lock()
	a.err = err
	a.mu.Unlock()
	tell(a.more)
}

func (a *ahead) size() int64 { a.mu.Lock(); defer a.mu.Unlock(); return a.n }

// take is the next part, waiting for it. The parts that came before an error come first.
func (a *ahead) take(ctx context.Context) ([]byte, error) {
	for {
		a.mu.Lock()
		if len(a.parts) > 0 {
			p := a.parts[0]
			a.parts[0] = nil
			a.parts = a.parts[1:]
			a.n -= int64(len(p))
			a.mu.Unlock()
			tell(a.room)
			return p, nil
		}
		err := a.err
		a.mu.Unlock()
		if err != nil {
			return nil, err
		}
		select {
		case <-a.more:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

func heardKey(id string, st yt.Stream, size int64) string {
	return fmt.Sprintf("%s %d %d", id, st.Itag, size)
}

// readAhead fetches [pos, end] of the song into a. A range is asked for only once all of it fits,
// so its connection never waits for the player.
func (d *daemon) readAhead(ctx context.Context, a *ahead, st yt.Stream, size int64, id, format string, pos, end int64) {
	rate := int64(st.Bitrate) / 8 * gentle
	if rate <= 0 {
		rate = 320_000 / 8 * gentle
	}
	key := heardKey(id, st, size)
	at := pos // of the next bytes to come
	add := func(p []byte) {
		p = append([]byte(nil), p...)
		d.heard.put(key, at, p)
		at += int64(len(p))
		a.add(p)
		if a.size() > aheadLow {
			select {
			case <-time.After(time.Duration(len(p)) * time.Second / time.Duration(rate)):
			case <-ctx.Done():
			}
		}
	}
	for n := int64(firstRange); pos <= end; {
		if p := d.heard.at(key, pos); p != nil {
			p = p[:min(int64(len(p)), end-pos+1)]
			for a.size()+int64(len(p)) > aheadMax {
				select {
				case <-a.room:
				case <-ctx.Done():
					return
				}
			}
			a.add(p)
			pos += int64(len(p))
			continue
		}
		n = min(n, end-pos+1)
		for a.size()+n > aheadMax {
			select {
			case <-a.room:
			case <-ctx.Done():
				return
			}
		}
		at = pos
		got, err := d.fetchRange(ctx, &st, size, id, format, pos, pos+n-1, add)
		if err != nil {
			if ctx.Err() == nil {
				log.Printf("relay %s at %d: %v", id, pos, err)
				d.cardLog("song %s stopped at %d%% (%s, itag %d): %s", id, pos*100/size, st.Client, st.Itag, plain(err))
			}
			a.end(err)
			return
		}
		pos += got
		n = songRange
	}
	d.whole.Store(true)
	a.end(io.EOF)
}
