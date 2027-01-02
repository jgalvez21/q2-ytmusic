# YouTube Music for Q2 Pod

A Q2 Pod card app for the Shanling Q2. It appears in **Streaming → YouTube Music** next to Spotify,
Deezer and Jellyfin, and it does the following:

- **Shuffle My Library.** Shuffles your library's Songs, every song once per round with no 30-song
  limit. When a round ends it reshuffles and keeps playing (on repeat). Shuffle on Liked Songs or any
  playlist works the same way.
- **Songs, Liked Songs, Playlists and Search.** Press a song to play that list from it.
- **Albums, Artists, Subscriptions and Podcasts.** The rest of your library, under Playlists. An artist
  opens your library's songs of theirs, with a row for the artist's own page; a podcast, its newest 200
  episodes.
- **Home and Explore.** Home is your account's own: Listen again, Quick picks, mixes and what else
  YouTube Music picks for you. Explore has new releases, charts, moods and genres, and what's trending.
  Albums, playlists and artists open from both. Hold Play/Pause on a song of a shelf to save it to
  your library. Podcasts are left out of these two.
- **Search by artist or title.** An artist's name lists that artist's songs only; a title, the official
  releases with that name. Karaoke, tributes and covers that say so are left out.
- **Icons.** Every row without a cover has a simple icon at its left, in the menu and on every other page.
- **Covers in lists.** Each song has its cover at its left, in every list of songs. They come in small,
  one at a time while music streams, and are kept in the Q2's memory, not on the card.
- **Lyrics** on Now Playing's own lyrics page (swipe the cover), lit word by word when they can be had so,
  else line by line. They come from [LRCLIB](https://lrclib.net), which is asked for each song's title and
  artist without your account, and from YouTube Music itself when LRCLIB has none with times. They're
  fetched ahead, while the song before plays. **Settings → Lyrics** turns them off.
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
- **Premium Audio.** With YouTube Music Premium, songs stream as 256 kbps AAC instead of 128 kbps,
  played by the Q2 itself. It needs [Q2 Sync](https://github.com/jgalvez21/q2-sync) on a Windows PC
  to prepare YouTube's player for the card (see below).

Needs Q2 Pod 2.0 or later (1.7.3 or later for streaming). Without the `now` feature, shuffle can't
continue past one queue of about 1,500 songs.

## Install

Unzip `q2-ytmusic-v1.8.0-*.zip` at the root of the Q2's microSD card. That creates a hidden `.ytmusic`
folder. Put the card back and open **Streaming → YouTube Music**. When updating from 1.3 or older, turn
the Q2 off and on first; later versions start by themselves once the music stops.

## Sign in (once)

The app signs in with your browser's YouTube Music cookies, the same way ytmusicapi does.

1. On the Q2, press **Sign In**, then press it again for the QR code.
2. On a computer on the same Wi-Fi, open the address shown on the Q2 (or scan the code with a phone
   and open that address on the computer) and follow the steps on the page: copy the `cookie`
   request header of a `browse` request on music.youtube.com and paste it there. Type the PIN if
   it asks for one. Sign in from a private window and close it without signing out: an everyday
   browser keeps renewing its sign-in, and the Q2's copy can end sooner.

Alternative: save the cookies as `cookies.txt` (a Netscape cookies file, or just the Cookie header)
in the card's `.ytmusic` folder, then open the app. The file is read and then deleted.

The sign-in is kept in `.ytmusic/auth.json` on the card. **Settings → Sign Out** removes it.

## Premium Audio (256 kbps)

YouTube gives 256 kbps AAC (itag 141) only to Premium accounts, and only through clients that run
YouTube's player JavaScript to unscramble each stream address. The Q2 has 128 MB of memory, too
little to prepare that player itself (about 160 MB), so the work is split:

1. **On the PC, Q2 Sync** downloads YouTube's current TV player, prepares it with yt-dlp's EJS and
   compiles it to QuickJS bytecode, then checks it gives the same answers as the original. It
   writes `.ytmusic/player/player.qbc` and `player.json` to the card. With **Update automatically**
   on it does this after every sync, and only when YouTube has changed the player.
2. **On the Q2**, the app runs that bytecode in its own QuickJS (`qjs`, about 17 MB while playing,
   stopped after 15 idle minutes), asks YouTube's TV client for the song with your sign-in, and
   unscrambles the 256k address. The next song is prepared while the current one plays.

**Settings → Premium Audio** turns it on or off and shows its state: 256 kbps with the player's
date, or why it's on 128k (no player yet, the account isn't Premium, YouTube changed the player).
Whenever 256k isn't available a song plays at 128 kbps as before, so nothing stops playing. When
YouTube changes its player, songs drop to 128k until Q2 Sync updates the card again.

The player stays on your card: it isn't in this repository or its releases.

## Settings

- **Premium Audio**: 256 kbps with Premium (above). On by default once Q2 Sync has prepared a player.
- **Stream Format**: AAC (m4a, default) or Opus (WebM).
- **Compatibility Mode**: if songs show but stay silent, this repackages the audio as plain AAC
  through the Q2's ffmpeg. Seeking doesn't work in this mode.
- **Lyrics**: on by default (above).
- **Refresh Library**: reloads Songs and Liked Songs. The app also does this on its own once a day.

## When YouTube changes things

Streams come from YouTube's player API for clients that need no JavaScript (the same ones yt-dlp
uses, as of December 2026: visionOS, then Quest, then iPhone). If songs stop playing, put a
`players.json` file in `.ytmusic` with newer client details from yt-dlp's `_base.py`, in this
format:

```json
[{"clientName":"VISIONOS","clientVersion":"1.02","clientId":101,"userAgent":"…","extra":{"deviceMake":"Apple"}}]
```

The log is in `/tmp/q2-ytmusic.log` on the Q2. Crashes, songs that stopped partway and Premium Audio's
errors go to `.ytmusic/log.txt` on the card, without addresses or cookies.

## Build

```sh
go test ./...
contrib/shanlingq2/build.sh target/shanlingq2   # static Go for MIPS32 LE, softfloat, nan2008 marked
```

The build also compiles QuickJS-ng v0.18.0 for the Q2 with Zig (`pip install ziglang==0.17.1`), from
the pinned release (`contrib/qjs/build-qjs.sh`). The same script builds the WebAssembly QuickJS that
Q2 Sync uses (`build-qjs.sh wasm`): both must be the same version, since bytecode is only read by
the QuickJS that wrote it. Both builds are reproducible byte for byte.

`Q2YTM_LIVE=1 go test ./internal/yt -run Live -v` opens Explore and Home on the real YouTube Music,
without an account. `Q2YTM_LIVE=1 go test ./internal/lyrics ./internal/yt -run 'TestLive$|LiveLyrics' -v`
does the same for lyrics.

To run the solver tests, put `qjs` (`build-qjs.sh host`), `solver/serve.js`, a compiled
`player.qbc` and its `answers.json` in a folder and set `Q2YTM_SOLVER` to it.

## Credits

`internal/q2spot`, `internal/q2`, `internal/qr`, `internal/tlsroots` and the launcher, packaging and
build scripts come from q2-subsonic / q2-filebrowser (MIT). The card's `qjs` is QuickJS-ng (MIT), and
the player is prepared by yt-dlp's EJS (Unlicense) in Q2 Sync. See NOTICE.

## Sponsor

If YouTube Music for Q2 Pod is useful to you, you can support it on [GitHub Sponsors](https://github.com/sponsors/jgalvez21). ♥

## License

MIT. See [LICENSE](LICENSE) and [NOTICE](NOTICE).
