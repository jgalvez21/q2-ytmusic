package main

import (
	"strings"
	"testing"
	"time"
)

func TestBluetoothWatch(t *testing.T) {
	var b btWatch
	at, sent := time.Unix(1000, 0), uint32(0xffff0000) // about to wrap
	look := func(linked bool, bytes uint32, song string, sec int) string {
		at, sent = at.Add(7*time.Second), sent+bytes
		return b.check(at, linked, sent, true, song, sec)
	}
	for i, c := range []struct {
		linked bool
		bytes  uint32
		song   string
		sec    int
		want   string
	}{
		{true, 0, "7 1", 0, "linked"},
		{true, 240_000, "7 1", 5, ""}, // music
		{true, 300, "7 1", 10, "no sound leaves"},
		{true, 300, "7 1", 15, ""}, // said once
		{true, 0, "7 2", 0, ""},    // another song, still silent
		{true, 300, "7 2", 5, ""},
		{true, 240_000, "7 2", 10, "leaves again"},
		{true, 0, "", 0, ""}, // paused
		{true, 0, "7 2", 10, ""},
		{true, 240_000, "7 2", 15, ""},
		{false, 0, "7 2", 20, "link went"},
		{false, 0, "7 2", 25, ""}, // on the jack
	} {
		if got := look(c.linked, c.bytes, c.song, c.sec); c.want == "" && got != "" || !strings.Contains(got, c.want) {
			t.Fatalf("look %d: %q, want %q", i, got, c.want)
		}
	}
}
