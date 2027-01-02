package main

import (
	"embed"
	"os"
	"path/filepath"
	"strconv"

	"q2-ytmusic/internal/q2spot"
	"q2-ytmusic/internal/yt"
)

// The icons at the left of every row without a cover, put there as a cover is (covers.go): the
// firmware has no other place for a picture in a card app's list. Drawn by contrib/menu-icons.py. Two
// rows alike in URI and context share one file, so an info row that isn't to have the plain "info"
// icon has its icon's name as its URI, which the firmware does nothing with.
//
//go:embed icons/*.jpg
var menuIcons embed.FS

const iconURL = "icon:" // before an icon's name, where a cover has its URL

// iconNames are the icons of the rows whose URI, the op they open, isn't an icon's name itself.
var iconNames = map[string]string{"inorder": "play", "dlall": "downloads", "dlid": "downloads", "dlpause": "pause",
	"dlresume": "play", "dlcancel": "cancel", "dlretry": "reload", "dlclear": "clear", "like": "liked",
	"newpl": "add", "addpl": "playlists", "pl": "playlists", "album": "albums", "artist": "artists", "podcast": "podcasts"}

// kindIcons are the icons of what a shelf of Home or Explore holds.
var kindIcons = map[string]string{yt.KindSong: "songs", yt.KindPlaylist: "playlists", yt.KindAlbum: "albums",
	yt.KindArtist: "artists", yt.KindPodcast: "podcasts", yt.KindPage: "page"}

// iconOf is the name of row r's icon, "" for a row that has none: a song, whose cover it waits for.
func iconOf(r q2spot.Row) string {
	name := r.Icon
	switch {
	case name != "":
	case r.Kind == "info" && r.URI == "":
		name = "info"
	case iconNames[r.URI] != "":
		name = iconNames[r.URI]
	default:
		name = r.URI
	}
	if f, err := menuIcons.Open("icons/" + name + ".jpg"); err != nil {
		return ""
	} else {
		f.Close()
	}
	return name
}

// putIcon makes file the icon name. A list may be asked for every 2 s: a file already right is left
// alone. Called with c.mu held.
func (c *covers) putIcon(name, file string) {
	if c.iconed[file] == name {
		return
	}
	src := filepath.Join(c.dir, "c", "icon-"+name)
	if !exists(src) {
		b, err := menuIcons.ReadFile("icons/" + name + ".jpg")
		if err != nil || os.WriteFile(src, b, 0o644) != nil {
			os.Remove(src) // no room in /tmp: the row without it
			return
		}
	}
	c.put(src, file)
	c.iconed[file] = name
}

// windowOps are the ops of long lists whose cursor is their first argument; the rest have an argument
// of their own before it.
var windowOps = map[string]bool{"songs": true, "liked": true, "albums": true, "artists": true, "subs": true,
	"podcasts": true, "home": true, "explore": true}

// pictures gives the rows of the reply to req their covers and icons.
func (d *daemon) pictures(req q2spot.Request, rows []q2spot.Row) {
	if len(rows) == 0 || !d.caps().Art {
		return
	}
	for _, r := range rows {
		if r.Kind == "progress" { // the firmware draws no pictures in a list with a bar
			return
		}
	}
	list, cursor := req.Op, req.Arg(0)
	if !windowOps[req.Op] {
		list, cursor = req.Op+" "+req.Arg(0), req.Arg(1)
	}
	first := true
	if off, err := strconv.Atoi(cursor); err == nil {
		first = off%winRows == 0
	}
	d.covers.show(list, rows, first)
}
