package yt

import (
	"context"
	"net/http"
	"strconv"
	"strings"
)

// LyricLine is a line of a song's lyrics and when it starts, in milliseconds.
type LyricLine struct {
	MS   int
	Text string
}

// Only the parts of the answers that are read are asked for: the phone app's lyrics page, the one with
// times, is 640 KB without this, and 10 KB with it.
const (
	lyricsTab  = "contents.singleColumnMusicWatchNextResultsRenderer.tabbedRenderer.watchNextTabbedResultsRenderer.tabs.tabRenderer.endpoint.browseEndpoint.browseId"
	lyricsPage = "contents"
)

// Lyrics is YouTube Music's own lyrics of a song, asked without the sign-in, and whether its lines are
// timed. None is no error.
func (c *Client) Lyrics(ctx context.Context, id string) (lines []LyricLine, timed bool, err error) {
	resp, err := c.masked(ctx, "next", lyricsTab, map[string]any{"videoId": id}, "WEB_REMIX", str(c.musicContext(), "client", "clientVersion"), desktopUA)
	if err != nil {
		return nil, false, err
	}
	page := ""
	walk(resp, func(m map[string]any) bool {
		if b := str(m, "browseEndpoint", "browseId"); strings.HasPrefix(b, "MPLY") {
			page = b
		}
		return page == ""
	})
	if page == "" {
		return nil, false, nil
	}
	resp, err = c.masked(ctx, "browse", lyricsPage, map[string]any{"browseId": page}, "ANDROID_MUSIC", "7.21.50",
		"com.google.android.apps.youtube.music/7.21.50 (Linux; U; Android 14)")
	if err != nil {
		return nil, false, err
	}
	timed = true
	walk(resp, func(m map[string]any) bool {
		l := asList(m["timedLyricsData"])
		for _, x := range l {
			ms, err := strconv.Atoi(str(x, "cueRange", "startTimeMilliseconds"))
			timed = timed && err == nil && ms >= 0
			lines = append(lines, LyricLine{ms, str(x, "lyricLine")})
		}
		return l == nil
	})
	return lines, timed && len(lines) > 0, nil
}

func (c *Client) masked(ctx context.Context, ep, mask string, body map[string]any, name, version, ua string) (map[string]any, error) {
	body["context"] = map[string]any{"client": map[string]any{"clientName": name, "clientVersion": version, "hl": "en"}}
	h := http.Header{}
	h.Set("User-Agent", ua)
	h.Set("Origin", musicOrigin)
	h.Set("X-Goog-FieldMask", mask)
	return c.postJSON(ctx, c.MusicBase+"/youtubei/v1/"+ep+"?prettyPrint=false", h, body, ep)
}
