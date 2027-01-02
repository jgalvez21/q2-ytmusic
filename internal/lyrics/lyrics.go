// Package lyrics finds a song's lyrics on LRCLIB (https://lrclib.net/docs), timed by the word when it
// has them so, and writes them as the LRC that Q2 Pod's lyrics page reads (q2-pod's patch/lyrics.c):
// "[mm:ss.xxx]" before a line and, by the word, "<mm:ss.xxx>" before each word.
package lyrics

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// Kind is how finely lyrics are timed.
type Kind int

const (
	None Kind = iota
	Plain
	Lines
	Words
)

// Max is under the 64 KB that Q2 Pod reads of a song's lyrics.
const Max = 60 << 10

// Lyrics are a song's, as LRC; Instrumental is a song known to have none.
type Lyrics struct {
	Kind         Kind
	LRC          string
	Instrumental bool
}

// Song is what is known of the song looked for.
type Song struct {
	Title, Artist, Album string
	Seconds              int
}

// Busy is LRCLIB asking to be left alone for a while.
type Busy struct{ After time.Duration }

func (b *Busy) Error() string { return fmt.Sprintf("LRCLIB is busy for %v", b.After) }

type Client struct {
	HTTP  *http.Client
	Base  string // "https://lrclib.net"
	Agent string // LRCLIB asks clients to name themselves
}

type summary struct {
	ID           int64   `json:"id"`
	Track        string  `json:"trackName"`
	Artist       string  `json:"artistName"`
	Album        string  `json:"albumName"`
	Duration     float64 `json:"duration"`
	Instrumental bool    `json:"instrumental"`
	Word         bool    `json:"hasWordSync"`
	Plain        bool    `json:"hasPlainLyrics"`
	Synced       bool    `json:"hasSyncedLyrics"`
}

// near is how far, in seconds, a recording's length may be from the song's: past it, it is likely
// another recording, whose times don't fit.
const near = 2.5

// Find is the song's best lyrics on LRCLIB: two small requests, a search without the texts and the one
// record chosen. A song it doesn't have is Lyrics{} and no error.
func (c *Client) Find(ctx context.Context, s Song) (Lyrics, error) {
	if s.Title == "" || s.Artist == "" || s.Seconds <= 0 {
		return Lyrics{}, nil
	}
	q := url.Values{"track_name": {clean(s.Title)}, "artist_name": {firstArtist(s.Artist)}}
	var found []summary
	if err := c.get(ctx, "/api/v2/search?"+q.Encode(), &found); err != nil {
		return Lyrics{}, err
	}
	b, ok := best(s, found)
	switch {
	case !ok:
		return Lyrics{}, nil
	case b.Instrumental:
		return Lyrics{Instrumental: true}, nil
	}
	var r struct {
		Plain  string `json:"plainLyrics"`
		Synced string `json:"syncedLyrics"`
		File   string `json:"lyricsfile"`
		Word   bool   `json:"hasWordSync"`
	}
	if err := c.get(ctx, "/api/get/"+strconv.FormatInt(b.ID, 10), &r); err != nil {
		return Lyrics{}, err
	}
	if r.Word {
		if lrc, ok := wordLRC(r.File); ok {
			return Lyrics{Kind: Words, LRC: lrc}, nil
		}
	}
	if stamp.MatchString(r.Synced) {
		return Lyrics{Kind: Lines, LRC: cut(r.Synced)}, nil
	}
	if strings.TrimSpace(r.Plain) != "" {
		return Lyrics{Kind: Plain, LRC: cut(r.Plain)}, nil
	}
	return Lyrics{}, nil
}

var stamp = regexp.MustCompile(`(?m)^\[\d+:\d\d[.:\]]`)

func (c *Client) get(ctx context.Context, path string, into any) error {
	req, err := http.NewRequestWithContext(ctx, "GET", c.Base+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", c.Agent)
	res, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	switch {
	case res.StatusCode == 429 || res.StatusCode == 503:
		n, _ := strconv.Atoi(res.Header.Get("Retry-After"))
		return &Busy{time.Duration(min(max(n, 30), 3600)) * time.Second}
	case res.StatusCode == 404:
		return nil // none: into stays empty
	case res.StatusCode != 200:
		return fmt.Errorf("LRCLIB: HTTP %d", res.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return err
	}
	if json.Unmarshal(b, into) != nil {
		return errors.New("LRCLIB: an answer that can't be read")
	}
	return nil
}

// best is the record to use: the same title, artist and length, by the word rather than by the line.
func best(s Song, found []summary) (b summary, ok bool) {
	title, album := key(s.Title, s.Artist), fold(s.Album)
	top := -1.0
	for _, f := range found {
		off := f.Duration - float64(s.Seconds)
		if off < 0 {
			off = -off
		}
		if off > near || key(f.Track, f.Artist) != title || !sameArtist(s.Artist, f.Artist) {
			continue
		}
		score := 10 - off
		switch {
		case f.Word:
			score += 300
		case f.Synced:
			score += 200
		case f.Plain:
			score += 100
		case !f.Instrumental:
			continue
		}
		if album != "" && fold(f.Album) == album {
			score += 1.5
		}
		if score > top {
			top, b, ok = score, f, true
		}
	}
	return b, ok
}

var (
	brackets = regexp.MustCompile(`\s*[(\[]([^()\[\]]*)[)\]]`)
	dashed   = regexp.MustCompile(`\s+[-–—]\s+([^-–—]*)$`)
	featured = regexp.MustCompile(`(?i)\s+(feat\.?|ft\.?|featuring)\s.*$`)
	// what a title says besides the song's name without it being another recording
	aside = regexp.MustCompile(`(?i)^(feat\b|ft\b|featuring\b|with\b|con\b|prod\b)|\b(remaster(ed)?|remasterizad[oa]|official|oficial|lyrics?|letra|explicit|audio|video|videoclip|visuali[sz]er)\b`)
)

// clean is a title without who else sings in it, "Remastered 2009" and the like. What makes it another
// recording, as "(Live)" or "(Remix)", stays.
func clean(title string) string {
	t := brackets.ReplaceAllStringFunc(title, func(b string) string {
		if aside.MatchString(strings.Trim(b, " ()[]")) {
			return ""
		}
		return b
	})
	if m := dashed.FindStringSubmatchIndex(t); m != nil && aside.MatchString(t[m[2]:m[3]]) {
		t = t[:m[0]]
	}
	if t = strings.TrimSpace(featured.ReplaceAllString(t, "")); t == "" {
		return title
	}
	return t
}

// key is a title to compare, without the artist some put before it ("Coldplay - Yellow").
func key(title, artist string) string {
	title = clean(title)
	if a, rest, ok := strings.Cut(title, " - "); ok && sameArtist(a, artist) {
		title = rest
	}
	return fold(title)
}

var joined = regexp.MustCompile(`(?i)\s*(?:,|;|/|&|\s(?:feat\.?|ft\.?|featuring|and|y|x)\s)\s*`)

func firstArtist(s string) string {
	if first := strings.TrimSpace(joined.Split(s, 2)[0]); first != "" {
		return first
	}
	return s
}

// sameArtist is whether a and b have an artist in common.
func sameArtist(a, b string) bool {
	if fold(a) == fold(b) {
		return true
	}
	have := map[string]bool{}
	for _, x := range joined.Split(a, -1) {
		have[fold(x)] = true
	}
	for _, x := range joined.Split(b, -1) {
		if f := fold(x); f != "" && have[f] {
			return true
		}
	}
	return false
}

var accents = strings.NewReplacer("á", "a", "à", "a", "â", "a", "ä", "a", "ã", "a", "å", "a", "é", "e", "è", "e", "ê", "e", "ë", "e",
	"í", "i", "ì", "i", "î", "i", "ï", "i", "ó", "o", "ò", "o", "ô", "o", "ö", "o", "õ", "o", "ø", "o", "ú", "u", "ù", "u", "û", "u", "ü", "u",
	"ñ", "n", "ç", "c", "ý", "y", "&", " and ", "'", "", "’", "")

// fold is s in lower case without accents and punctuation.
func fold(s string) string {
	s = accents.Replace(strings.ToLower(s))
	return strings.Join(strings.FieldsFunc(s, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !unicode.IsMark(r) }), " ")
}

// cut is s in lines of its own, at most Max bytes of whole ones.
func cut(s string) string {
	s = strings.NewReplacer("\r\n", "\n", "\r", "\n", "\x00", "").Replace(s)
	if len(s) > Max {
		s = s[:max(0, strings.LastIndexByte(s[:Max], '\n'))]
	}
	return s
}

// Line is a line of lyrics and when it starts.
type Line struct {
	MS   int
	Text string
}

// FromLines are lyrics timed by the line, or plain ones.
func FromLines(l []Line, timed bool) Lyrics {
	var b strings.Builder
	some := false
	for _, x := range l {
		some = some || strings.Trim(x.Text, " ♪\r\n") != ""
		if timed {
			b.WriteString("[" + clock(x.MS) + "]")
		}
		b.WriteString(strings.NewReplacer("\n", " ", "\r", " ").Replace(x.Text) + "\n")
	}
	switch {
	case !some:
		return Lyrics{}
	case timed:
		return Lyrics{Kind: Lines, LRC: cut(b.String())}
	}
	return Lyrics{Kind: Plain, LRC: cut(b.String())}
}

func clock(ms int) string { return fmt.Sprintf("%02d:%02d.%03d", ms/60000, ms/1000%60, ms%1000) }
