package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"q2-ytmusic/internal/q2spot"
	"q2-ytmusic/internal/yt"
)

// Covers at the left of a list's songs (q2-pod's docs/librespot.md, "art"): the firmware draws a row
// with the JPEG at /tmp/q2-ytmusic.art/<key>.jpg, key being the row's URI and context hashed. It looks
// for the files once, as the list is drawn, and reads each as its row comes on screen. So every song
// has a file before the reply goes out, its cover or a plain one until the cover is in: a row further
// down shows its own by the time it is scrolled to. The reply waits a little for the first rows'.
//
// The covers themselves are kept in /tmp too, one for all the songs of an album, never on the card,
// where each small file would take a whole cluster.

const (
	coverPx    = 64  // what the firmware draws
	coversKept = 120 // of about 4 KB, for lists opened again
	coverFirst = 8   // the rows a list's first page waits for: the screen's and a few more
	coverFails = 3   // failures in a row that mean there is no network: the rest are left
)

var (
	coverWait     = 1500 * time.Millisecond // the most a list's first page waits for its covers
	coverWaitMore = 700 * time.Millisecond  // and a later page
)

var errNoCover = errors.New("no such cover")

type coverJob struct {
	url   string
	files []string // the rows waiting for it
	done  chan struct{}
}

type covers struct {
	dir     string
	playing func() bool // a song is streaming: covers leave it most of the Wi-Fi
	get     func(ctx context.Context, url string) ([]byte, error)

	mu      sync.Mutex
	kept    map[string]bool // the covers in dir/c, by URL
	order   []string        // and the order they came in
	missing map[string]bool // those the server doesn't have
	jobs    map[string]*coverJob
	queue   []*coverJob
	workers int
	fails   int
	list    string                       // the list shown last
	rows    map[string]map[string]string // each list's row files and the cover each is for
	iconed  map[string]string            // the row files that are an icon now, and which
	prev    string                       // the list before it, still on screen while the next is made
}

func newCovers(d *daemon) *covers {
	c := &covers{dir: filepath.Join(d.tmp, "q2-"+appID+".art"), playing: func() bool { return relaying.Load() > 0 },
		kept: map[string]bool{}, missing: map[string]bool{}, jobs: map[string]*coverJob{}, rows: map[string]map[string]string{}, iconed: map[string]string{}}
	c.get = func(ctx context.Context, url string) ([]byte, error) { return getCover(ctx, d.http, url) }
	os.RemoveAll(c.dir)
	return c
}

// rowFile is the name the firmware looks for row r's cover under.
func rowFile(r q2spot.Row) string {
	h := fnv.New32a()
	io.WriteString(h, r.URI+"\t"+r.Context)
	return fmt.Sprintf("%08x.jpg", h.Sum32())
}

func (c *covers) keptPath(url string) string {
	h := fnv.New64a()
	io.WriteString(h, url)
	return filepath.Join(c.dir, "c", fmt.Sprintf("%016x", h.Sum64()))
}

// show gives the rows of a reply for list their files, each its cover or its icon (menuicons.go), and
// waits for the first of the covers: on a list's first page those on screen.
func (c *covers) show(list string, rows []q2spot.Row, first bool) {
	if len(rows) == 0 {
		return
	}
	c.mu.Lock()
	if err := c.ready(); err != nil {
		c.mu.Unlock()
		return // no room in /tmp: the plain list
	}
	c.open(list, first)
	c.fails = 0
	var wait []*coverJob
	mine, old := c.rows[list], map[string]string{}
	if first { // another window of the list: the rows of the one on screen go once this is ready
		old, mine = mine, map[string]string{}
		c.rows[list] = mine
	}
	for _, r := range rows {
		file := rowFile(r)
		if r.Cover == "" {
			if icon := iconOf(r); icon != "" {
				mine[file] = iconURL + icon
				c.putIcon(icon, file)
			}
			continue
		}
		mine[file] = r.Cover
		if c.kept[r.Cover] {
			c.put(c.keptPath(r.Cover), file)
			continue
		}
		c.put(filepath.Join(c.dir, "c", "plain"), file)
		if c.missing[r.Cover] {
			continue
		}
		j := c.jobs[r.Cover]
		if j == nil {
			j = &coverJob{url: r.Cover, done: make(chan struct{})}
			c.jobs[r.Cover] = j
			c.queue = append(c.queue, j)
		}
		j.files = append(j.files, file)
		wait = append(wait, j)
	}
	for c.workers < min(c.most(), len(c.queue)) {
		c.workers++
		go c.work()
	}
	c.mu.Unlock()

	defer func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		for f := range old {
			if now := c.rows[list]; now == nil || now[f] == "" {
				c.drop(f)
			}
		}
	}()
	limit := coverWaitMore
	if first {
		limit = coverWait
		wait = wait[:min(coverFirst, len(wait))]
	}
	t := time.NewTimer(limit)
	defer t.Stop()
	for _, j := range wait {
		select {
		case <-j.done:
		case <-t.C:
			return
		}
	}
}

func (c *covers) ready() error {
	p := filepath.Join(c.dir, "c", "plain")
	if exists(p) {
		return nil
	}
	// the first time, or another took the folder away (an older run's launcher, ending late): nothing
	// of what was in it counts any more
	c.kept, c.order, c.iconed = map[string]bool{}, nil, map[string]string{}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	return os.WriteFile(p, plainCover(), 0o644)
}

// open makes list the one shown: the covers still wanted for what was shown before are dropped, and
// the files of all lists but it and the last are removed. Called with c.mu held.
func (c *covers) open(list string, first bool) {
	if first || c.list != list {
		c.dropQueue()
	}
	if c.list != list {
		c.prev, c.list = c.list, list
		for k, files := range c.rows {
			if k == c.prev || k == list {
				continue
			}
			for f := range files {
				if c.rows[c.prev][f] == "" { // a row may be in several lists: Shuffle, a playlist
					c.drop(f)
				}
			}
			delete(c.rows, k)
		}
	}
	if c.rows[list] == nil {
		c.rows[list] = map[string]string{}
	}
}

// dropQueue forgets the covers not asked for yet. Called with c.mu held.
func (c *covers) dropQueue() {
	for _, j := range c.queue {
		delete(c.jobs, j.url)
		close(j.done)
	}
	c.queue = nil
}

// put makes file the cover at src, whole at any moment. Called with c.mu held.
func (c *covers) put(src, file string) {
	dst := filepath.Join(c.dir, file)
	tmp := dst + ".tmp"
	os.Remove(tmp)
	if os.Link(src, tmp) != nil {
		return
	}
	os.Rename(tmp, dst)
	os.Remove(tmp) // a rename onto the same file leaves both names
	delete(c.iconed, file)
}

// drop removes a row's file. Called with c.mu held.
func (c *covers) drop(file string) {
	os.Remove(filepath.Join(c.dir, file))
	delete(c.iconed, file)
}

// most is how many covers are fetched at once: one while a song streams.
func (c *covers) most() int {
	if c.playing() {
		return 1
	}
	return 2 // the connections the client keeps open to a host
}

func (c *covers) work() {
	for {
		c.mu.Lock()
		if len(c.queue) == 0 || c.workers > c.most() {
			c.workers--
			c.mu.Unlock()
			return
		}
		j := c.queue[0]
		c.queue = c.queue[1:]
		c.mu.Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		b, err := c.get(ctx, j.url)
		cancel()
		c.mu.Lock()
		c.took(j, b, err)
		c.mu.Unlock()
	}
}

// took puts a fetched cover on the rows that wait for it. Called with c.mu held.
func (c *covers) took(j *coverJob, b []byte, err error) {
	delete(c.jobs, j.url)
	defer close(j.done)
	if err == nil {
		err = os.WriteFile(c.keptPath(j.url), b, 0o644)
	}
	if errors.Is(err, errNoCover) {
		c.missing[j.url] = true
		return
	}
	if err != nil {
		os.Remove(c.keptPath(j.url))
		if c.fails++; c.fails >= coverFails {
			c.dropQueue()
		}
		return
	}
	c.fails = 0
	c.kept[j.url] = true
	c.order = append(c.order, j.url)
	for _, f := range j.files {
		for _, files := range c.rows {
			if files[f] == j.url { // the row may be another song's by now
				c.put(c.keptPath(j.url), f)
				break
			}
		}
	}
	for len(c.order) > coversKept {
		os.Remove(c.keptPath(c.order[0]))
		delete(c.kept, c.order[0])
		c.order = c.order[1:]
	}
}

// getCover is the cover at url as a JPEG of coverPx square.
func getCover(ctx context.Context, h *http.Client, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return nil, errNoCover
	}
	res, err := h.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, 256<<10))
	if res.StatusCode == http.StatusNotFound {
		return nil, errNoCover
	}
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("cover: HTTP %d", res.StatusCode)
	}
	if err != nil {
		return nil, err
	}
	return squareCover(b)
}

// squareCover is JPEG b as the firmware takes it: as it is when it's square and small, else its
// middle, without the black bars YouTube puts over and under a wide picture in a 4:3 one.
func squareCover(b []byte) ([]byte, error) {
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(b))
	if err != nil || cfg.Width < 1 || cfg.Height < 1 || cfg.Width > 1280 || cfg.Height > 1280 {
		return nil, errNoCover
	}
	if cfg.Width == cfg.Height && cfg.Width <= coverPx {
		return b, nil
	}
	img, err := jpeg.Decode(bytes.NewReader(b))
	if err != nil {
		return nil, errNoCover
	}
	r := img.Bounds()
	side := min(r.Dx(), r.Dy())
	if r.Dx()*3 == r.Dy()*4 {
		side = r.Dx() * 9 / 16
	}
	x0, y0 := r.Min.X+(r.Dx()-side)/2, r.Min.Y+(r.Dy()-side)/2
	out := image.NewRGBA(image.Rect(0, 0, coverPx, coverPx))
	for y := 0; y < coverPx; y++ {
		for x := 0; x < coverPx; x++ {
			// the mean of the pixels under this one
			ax, bx := x*side/coverPx, max((x+1)*side/coverPx, x*side/coverPx+1)
			ay, by := y*side/coverPx, max((y+1)*side/coverPx, y*side/coverPx+1)
			var sr, sg, sb, n uint32
			for v := ay; v < by; v++ {
				for u := ax; u < bx; u++ {
					cr, cg, cb, _ := img.At(x0+u, y0+v).RGBA()
					sr, sg, sb, n = sr+cr>>8, sg+cg>>8, sb+cb>>8, n+1
				}
			}
			out.SetRGBA(x, y, color.RGBA{uint8(sr / n), uint8(sg / n), uint8(sb / n), 255})
		}
	}
	return encodeCover(out)
}

func encodeCover(img image.Image) ([]byte, error) {
	var w bytes.Buffer
	err := jpeg.Encode(&w, img, &jpeg.Options{Quality: 88})
	return w.Bytes(), err
}

// plainCover stands for a cover that isn't in: a grey square with a note, for light and dark themes.
func plainCover() []byte {
	img := image.NewRGBA(image.Rect(0, 0, coverPx, coverPx))
	in := func(x, y, cx, cy int) bool { // a note's head
		dx, dy := x-cx, y-cy
		return dx*dx*4+dy*dy*9 <= 144
	}
	for y := 0; y < coverPx; y++ {
		for x := 0; x < coverPx; x++ {
			c := color.RGBA{0x6e, 0x6e, 0x73, 255}
			if in(x, y, 23, 44) || in(x, y, 41, 41) || // two heads, their stems and the beam
				x >= 26 && x < 29 && y >= 20 && y < 44 || x >= 44 && x < 47 && y >= 17 && y < 41 ||
				x >= 26 && x < 47 && y >= 20-(x-26)/7 && y < 26-(x-26)/7 {
				c = color.RGBA{0xc7, 0xc7, 0xcc, 255}
			}
			img.SetRGBA(x, y, c)
		}
	}
	b, _ := encodeCover(img)
	return b
}

// coverOf is where song t's cover for a list is: its thumbnail, small, or for a video a frame.
func coverOf(t yt.Track) string {
	if u := yt.CoverURL(t.Thumb, coverPx); u != "" && u != t.Thumb {
		return u
	}
	if yt.ValidID(t.ID) {
		return "https://i.ytimg.com/vi/" + t.ID + "/default.jpg"
	}
	return ""
}
