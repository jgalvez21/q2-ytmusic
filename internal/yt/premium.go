package yt

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
)

// Premium audio: YouTube serves its 256 kbps AAC (itag 141) only to a signed-in Premium account,
// and only on clients that run YouTube's player JavaScript. Like yt-dlp's default for Premium, the
// app asks as the TV client (tv_downgraded) with the account's cookies and solves the two
// challenges in each URL (the signature and the "n" parameter) with yt-dlp's solver (EJS) run by
// QuickJS. Preparing YouTube's player for the solver takes more memory than the Q2 has, so the
// q2-ytmusic-prep tool does it on a computer and copies the result to the card (PremiumPlayer).

// PremiumItag is YouTube's AAC at 256 kbps, for Premium accounts.
const PremiumItag = 141

var (
	// ErrNotPremium is a TV answer without the 256 kbps stream: the account isn't Premium (or YouTube
	// didn't offer it for this song).
	ErrNotPremium = errors.New("YouTube offered no 256 kbps stream")
	// ErrNoPlayer is a card without a prepared player.
	ErrNoPlayer = errors.New("no prepared player: run q2-ytmusic-prep on a computer")
)

// TVPlayer is yt-dlp's tv_downgraded client: the TV's player, which takes an account's cookies and
// needs the player's JavaScript for its URLs. Its STS must carry the suffix 001 (8 digits), as the
// player prepared from the "tcl" variant does.
var TVPlayer = Player{Name: "TVHTML5", Version: "5.20260707", ID: 7,
	UserAgent: "Mozilla/5.0 (ChromiumStylePlatform) Cobalt/Version"}

// PremiumPlayer is a player q2-ytmusic-prep prepared, as player.json describes it.
type PremiumPlayer struct {
	ID       string `json:"id"`      // the player's version, e.g. "c271e571"
	Variant  string `json:"variant"` // "tcl"
	STS      int    `json:"sts"`     // its signatureTimestamp
	Made     string `json:"made"`    // when it was prepared (RFC 3339)
	QJS      string `json:"qjs"`     // the QuickJS version that compiled it: the Q2's must match
	EJS      string `json:"ejs"`     // the solver's version
	Bytecode string `json:"-"`       // player.qbc's path
}

var playerIDRe = regexp.MustCompile(`^[0-9a-f]{8,}$`)

// LoadPremiumPlayer reads dir/player.json and checks dir/player.qbc is there.
func LoadPremiumPlayer(dir string) (PremiumPlayer, error) {
	var p PremiumPlayer
	b, err := os.ReadFile(dir + "/player.json")
	if errors.Is(err, os.ErrNotExist) {
		return p, ErrNoPlayer
	}
	if err != nil {
		return p, err
	}
	if err := json.Unmarshal(b, &p); err != nil {
		return p, fmt.Errorf("player.json: %w", err)
	}
	if !playerIDRe.MatchString(p.ID) || p.STS < 10000 {
		return p, errors.New("player.json: no player id or STS")
	}
	p.Bytecode = dir + "/player.qbc"
	if _, err := os.Stat(p.Bytecode); err != nil {
		return p, ErrNoPlayer
	}
	return p, nil
}

// Challenger solves a player's challenges: n values and signatures, each to its answer.
type Challenger interface {
	Solve(ctx context.Context, n, sig []string) (nOut, sigOut map[string]string, err error)
}

// ResolvePremium asks the TV client, signed in, for videoID's 256 kbps AAC and solves its URL.
func (c *Client) ResolvePremium(ctx context.Context, solver Challenger, p PremiumPlayer, videoID string) (Stream, error) {
	if !ValidID(videoID) {
		return Stream{}, ErrUnplayable
	}
	if !c.SignedIn() {
		return Stream{}, ErrSignedOut
	}
	tv := TVPlayer
	client := map[string]any{"clientName": tv.Name, "clientVersion": tv.Version, "userAgent": tv.UserAgent,
		"hl": "en", "timeZone": "UTC", "utcOffsetMinutes": 0}
	user := map[string]any{}
	if c.pageID != "" {
		user["onBehalfOfUser"] = c.pageID
	}
	body := map[string]any{
		"context": map[string]any{"client": client, "user": user},
		"videoId": videoID,
		"playbackContext": map[string]any{"contentPlaybackContext": map[string]any{
			"html5Preference": "HTML5_PREF_WANTS", "signatureTimestamp": p.STS}},
		"contentCheckOk": true,
		"racyCheckOk":    true,
	}
	h := http.Header{}
	h.Set("User-Agent", tv.UserAgent)
	h.Set("Origin", ytOrigin)
	h.Set("X-Origin", ytOrigin)
	h.Set("X-YouTube-Client-Name", strconv.Itoa(tv.ID))
	h.Set("X-YouTube-Client-Version", tv.Version)
	h.Set("Cookie", c.cookie)
	h.Set("Authorization", c.authorization(ytOrigin))
	h.Set("X-Goog-AuthUser", c.authUser)
	if c.pageID != "" {
		h.Set("X-Goog-PageId", c.pageID)
	}
	if v := c.visitorID(); v != "" {
		h.Set("X-Goog-Visitor-Id", v)
	}
	resp, err := c.postJSON(ctx, c.YTBase+"/youtubei/v1/player?prettyPrint=false", h, body, "player")
	if err != nil {
		var ae *APIError
		if errors.As(err, &ae) && (ae.HTTP == 401 || ae.HTTP == 403) {
			return Stream{}, fmt.Errorf("%w (%v)", ErrSignedOut, ae) // with what YouTube said, for the log
		}
		return Stream{}, err
	}
	if known, in := loggedIn(resp); known && !in {
		// YouTube answers cookies it doesn't take as it does nobody's, with the 128 kbps streams
		return Stream{}, fmt.Errorf("%w (the TV player answered as signed out)", ErrSignedOut)
	}
	if st := str(resp, "playabilityStatus", "status"); st != "OK" {
		why := str(resp, "playabilityStatus", "reason")
		if why == "" {
			why = st
		}
		return Stream{}, errors.New(why)
	}
	var f map[string]any
	for _, x := range asList(get(resp, "streamingData", "adaptiveFormats")) {
		if str(x, "itag") == strconv.Itoa(PremiumItag) {
			f = asMap(x)
			break
		}
	}
	if f == nil {
		var got []string
		for _, x := range asList(get(resp, "streamingData", "adaptiveFormats")) {
			if strings.HasPrefix(str(x, "mimeType"), "audio/") {
				got = append(got, str(x, "itag"))
			}
		}
		return Stream{}, fmt.Errorf("%w (signed in; audio offered: %s)", ErrNotPremium, strings.Join(got, " "))
	}
	raw, s, sp := str(f, "url"), "", "signature"
	if raw == "" {
		cipher, err := url.ParseQuery(str(f, "signatureCipher"))
		if err != nil {
			return Stream{}, fmt.Errorf("signatureCipher: %w", err)
		}
		raw, s = cipher.Get("url"), cipher.Get("s")
		if v := cipher.Get("sp"); v != "" {
			sp = v
		}
		if raw == "" || s == "" {
			return Stream{}, errors.New("signatureCipher without url or s")
		}
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return Stream{}, errors.New("bad stream URL")
	}
	q := u.Query()
	var nIn, sigIn []string
	if n := q.Get("n"); n != "" {
		nIn = []string{n}
	}
	if s != "" {
		sigIn = []string{s}
	}
	if len(nIn)+len(sigIn) > 0 {
		nOut, sigOut, err := solver.Solve(ctx, nIn, sigIn)
		if err != nil {
			return Stream{}, fmt.Errorf("solver: %w", err)
		}
		if len(nIn) > 0 {
			v := nOut[nIn[0]]
			if v == "" || v == nIn[0] {
				return Stream{}, errors.New("solver: no answer for n")
			}
			q.Set("n", v)
		}
		if len(sigIn) > 0 {
			v := sigOut[sigIn[0]]
			if v == "" {
				return Stream{}, errors.New("solver: no answer for the signature")
			}
			q.Set(sp, v)
		}
		u.RawQuery = q.Encode()
	}
	st := Stream{URL: u.String(), Mime: str(f, "mimeType"), Itag: PremiumItag, UserAgent: tv.UserAgent, Client: tv.Name}
	st.Size, _ = strconv.ParseInt(str(f, "contentLength"), 10, 64)
	st.Bitrate, _ = strconv.Atoi(str(f, "bitrate"))
	st.Expires = expiry(st.URL)
	if !strings.HasPrefix(st.Mime, "audio/mp4") {
		st.Mime = "audio/mp4"
	}
	return st, nil
}
