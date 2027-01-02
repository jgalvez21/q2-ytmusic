package yt

import (
	"context"
	"net/http"
	"os"
	"testing"
)

func TestLiveLyrics(t *testing.T) {
	if os.Getenv("Q2YTM_LIVE") == "" {
		t.Skip("no Q2YTM_LIVE")
	}
	c := New(http.DefaultClient, "", "", "")
	for id, want := range map[string]bool{"lYBUbBu4W08": true, "fJ9rUzIMcZQ": false} {
		l, timed, err := c.Lyrics(context.Background(), id)
		t.Logf("%s: %d lines, timed %v, %v", id, len(l), timed, err)
		if err != nil || len(l) < 10 || timed != want {
			t.Errorf("%s: %d lines, timed %v, %v", id, len(l), timed, err)
		}
	}
}
