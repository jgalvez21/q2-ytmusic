package main

import (
	"embed"
	"os"
	"path/filepath"

	"q2-ytmusic/internal/q2spot"
)

// The menu's icons, at the left of its rows as a song's cover is (covers.go): the firmware has no
// other place for a picture in a card app's list. Drawn by contrib/menu-icons.py, one for each op the
// menu opens. A row's file is named by its URI and context, whatever list it is in, so the menu's rows
// must differ in them from the rows of the lists below it: see menuShuffle and the menu's Search.
//
//go:embed icons/*.jpg
var menuIcons embed.FS

// menuShuffle is the context of Shuffle My Library: "lib 0" to the app, yet not the Shuffle row's of Songs.
const menuShuffle = "lib 00"

// icons gives the menu's rows their files, before the reply goes out. The menu is asked for every 2 s
// while it loads: a file already there is left alone.
func (c *covers) icons(rows []q2spot.Row) {
	for _, r := range rows {
		b, err := menuIcons.ReadFile("icons/" + r.URI + ".jpg")
		if err != nil {
			continue
		}
		p := filepath.Join(c.dir, rowFile(r))
		if exists(p) {
			continue
		}
		if os.MkdirAll(c.dir, 0o755) != nil || os.WriteFile(p+".tmp", b, 0o644) != nil || os.Rename(p+".tmp", p) != nil {
			os.Remove(p + ".tmp")
			return // no room in /tmp: the rows as they were
		}
	}
}

// noIcons takes them away: signed out, the menu is another and shares only some of its rows.
func (c *covers) noIcons(rows []q2spot.Row) {
	for _, r := range rows {
		os.Remove(filepath.Join(c.dir, rowFile(r)))
	}
}
