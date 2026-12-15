# YouTube Music for Q2 Pod

A Q2 Pod card app for the Shanling Q2. It appears in **Streaming → YouTube Music** next to Spotify,
Deezer and Jellyfin, and it does the following:

- **Shuffle Everything.** Shuffles your library's Songs and Liked Songs together, every song once per
  round with no 30-song limit. When a round ends it reshuffles and keeps playing (on repeat). Shuffle
  on any playlist works the same way.
- **Songs, Liked Songs, Playlists and Search.** Press a song to play that list from it.
- **Streaming** through the Q2's own player, with seeking, covers and Now Playing.
- **Downloads.** Hold Play/Pause on a song to save it to the card, or use **Download All** on a list.
  Files are tagged M4A in `YouTube Music/<Artist>/<Album>/`, the Q2's library scans them in, and a
  downloaded playlist also becomes a playlist on the Q2.
- **Song menu.** Now Playing's ⋯ opens the playing song's page: Save to or Remove from Library,
  Like, Add to Playlist… (or a New Playlist with it) and Download.
- **Search → Library.** Hold Play/Pause on a search result to save it to your library.
- **New Playlist.** On Playlists, typed with the Q2's own keyboard. Playlists you make on a computer
  or phone show up here by themselves.
- **Hearts.** Tapping the heart in Now Playing likes or un-likes the song on YouTube Music.

Needs Q2 Pod 2.0 or later (1.7.3 or later for streaming). Without the `now` feature, shuffle can't
continue past one queue of about 1,500 songs.

## Install

Unzip `q2-ytmusic-v1.1-*.zip` at the root of the Q2's microSD card. That creates a hidden `.ytmusic`
folder. Put the card back and open **Streaming → YouTube Music**.

## Sign in (once)

The app signs in with your browser's YouTube Music cookies, the same way ytmusicapi does.

1. On the Q2, press **Sign In**, then press it again for the QR code.
2. On a computer on the same Wi-Fi, open the address shown on the Q2 (or scan the code with a phone
   and open that address on the computer) and follow the steps on the page: copy the `cookie`
   request header of a `browse` request on music.youtube.com and paste it there. Type the PIN if
   it asks for one.

Alternative: save the cookies as `cookies.txt` (a Netscape cookies file, or just the Cookie header)
in the card's `.ytmusic` folder, then open the app. The file is read and then deleted.

The sign-in is kept in `.ytmusic/auth.json` on the card. **Settings → Sign Out** removes it.

## Settings

- **Stream Format**: AAC (m4a, default) or Opus (WebM).
- **Compatibility Mode**: if songs show but stay silent, this repackages the audio as plain AAC
  through the Q2's ffmpeg. Seeking doesn't work in this mode.
- **Refresh Library**: reloads Songs and Liked Songs. The app also does this on its own once a day.

## When YouTube changes things

Streams come from YouTube's player API for clients that need no JavaScript (the same ones yt-dlp
uses, as of December 2026: visionOS, then Quest, then iPhone). If songs stop playing, put a
`players.json` file in `.ytmusic` with newer client details from yt-dlp's `_base.py`, in this
format:

```json
[{"clientName":"VISIONOS","clientVersion":"1.02","clientId":101,"userAgent":"…","extra":{"deviceMake":"Apple"}}]
```

The log is in `/tmp/q2-ytmusic.log` on the Q2, and crashes go to `.ytmusic/log.txt` on the card.

## Build

```sh
go test ./...
contrib/shanlingq2/build.sh target/shanlingq2   # static Go for MIPS32 LE, softfloat, nan2008 marked
```

## Credits

`internal/q2spot`, `internal/q2`, `internal/qr`, `internal/tlsroots` and the launcher, packaging and
build scripts come from q2-subsonic / q2-filebrowser (MIT). See NOTICE.
