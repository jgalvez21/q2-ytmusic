package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"

	"q2-ytmusic/internal/yt"
)

// Premium audio (256 kbps AAC): YouTube's player, prepared on a computer by Q2 Sync, sits in the
// app's player/ folder; QuickJS (qjs, shipped with the app) and serve.js answer each stream URL's
// challenges from it (yt.Solver). Every failure falls back to the 128 kbps stream, so a song always
// plays: three songs in a row without a 256 kbps stream mark the account as not Premium for a while,
// and three failures in a row stop trying for one that grows (failPauses). The songs ahead are made
// ready together, so one moment's trouble is three failures: the first pause is short. Once
// 256 kbps works again, the songs ahead that got 128 meanwhile are made ready again (queue.go).

// qjsVersion is the QuickJS the app ships: a player compiled by another can't be loaded.
const qjsVersion = "quickjs-ng 0.18.0"

const (
	premiumTimeout  = 15 * time.Second
	notPremiumPause = time.Hour
	noOfferPause    = 5 * time.Minute // the same for an account that has got 256 kbps since the app started
	notPremiumSongs = 3               // songs in a row without 256 kbps: some have none, for anyone
)

// failPauses are the pauses after three failures in a row, and after each one more.
var failPauses = []time.Duration{time.Minute, 5 * time.Minute, 20 * time.Minute}

type premium struct {
	d *daemon

	mu        sync.Mutex
	player    yt.PremiumPlayer
	playerMod time.Time // player.json's mtime when it was read
	loadErr   error
	solver    *yt.Solver
	fails     int
	pauseTill time.Time
	pauses    int       // in a row, without a 256 kbps stream between them
	behind    bool      // songs may have got 128 kbps for a trouble that passes
	backAt    time.Time // when 256 kbps last worked again after one
	without   int       // songs in a row YouTube offered no 256 kbps for
	notPrem   time.Time // until when the account is taken as not Premium
	lastOK    time.Time
	lastErr   string
}

func (p *premium) dir() string { return p.d.path("player") }

// load reads player.json again when it changed (Q2 Sync wrote a newer player).
func (p *premium) load() (yt.PremiumPlayer, error) {
	st, err := os.Stat(filepath.Join(p.dir(), "player.json"))
	if err != nil {
		p.player, p.loadErr, p.playerMod = yt.PremiumPlayer{}, yt.ErrNoPlayer, time.Time{}
		return p.player, p.loadErr
	}
	if st.ModTime().Equal(p.playerMod) && (p.player.ID != "" || p.loadErr != nil) {
		return p.player, p.loadErr
	}
	pl, err := yt.LoadPremiumPlayer(p.dir())
	if err == nil && pl.QJS != qjsVersion {
		err = fmt.Errorf("the player was made for %s, not %s: update Q2 Sync and the app", pl.QJS, qjsVersion)
	}
	if p.solver != nil && pl.ID != p.player.ID {
		p.solver.Stop() // a new player: the next song starts the solver on it
		p.solver = nil
	}
	p.player, p.loadErr, p.playerMod = pl, err, st.ModTime()
	if err == nil {
		p.fails, p.pauses, p.pauseTill, p.lastErr = 0, 0, time.Time{}, ""
		log.Printf("premium: player %s (STS %d), prepared %s", pl.ID, pl.STS, pl.Made)
	}
	return pl, err
}

// solverFor is the solver on pl, its files copied to /tmp first: nothing keeps the card busy.
func (p *premium) solverFor(pl yt.PremiumPlayer) (*yt.Solver, error) {
	if p.solver != nil {
		return p.solver, nil
	}
	tmp := filepath.Join(p.d.tmp, "q2-"+appID+".solver")
	if err := os.MkdirAll(tmp, 0o755); err != nil {
		return nil, err
	}
	files := map[string]os.FileMode{"qjs": 0o755, "serve.js": 0o644, "player.qbc": 0o644}
	for name, mode := range files {
		src := filepath.Join(p.d.dir, name)
		if name == "player.qbc" {
			src = pl.Bytecode
		}
		if err := copyIfChanged(src, filepath.Join(tmp, name), mode); err != nil {
			return nil, fmt.Errorf("solver files: %w", err)
		}
	}
	p.solver = &yt.Solver{QJS: filepath.Join(tmp, "qjs"), Script: filepath.Join(tmp, "serve.js"),
		Player: filepath.Join(tmp, "player.qbc"), MemKB: 24 << 10}
	return p.solver, nil
}

func copyIfChanged(src, dst string, mode os.FileMode) error {
	si, err := os.Stat(src)
	if err != nil {
		return err
	}
	if di, err := os.Stat(dst); err == nil && di.Size() == si.Size() && !di.ModTime().Before(si.ModTime()) {
		return nil
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst+".tmp", os.O_WRONLY|os.O_CREATE|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	return os.Rename(dst+".tmp", dst)
}

// resolve is yt.Streams' Premium hook. An error falls back to the 128 kbps stream.
func (p *premium) resolve(ctx context.Context, videoID string) (yt.Stream, error) {
	if !p.d.settings().premiumOn() || !p.d.signedIn() {
		return yt.Stream{}, yt.ErrNoPlayer
	}
	p.mu.Lock()
	now := time.Now()
	if now.Before(p.pauseTill) || now.Before(p.notPrem) {
		p.mu.Unlock()
		return yt.Stream{}, yt.ErrNoPlayer
	}
	pl, err := p.load()
	var solver *yt.Solver
	if err == nil {
		solver, err = p.solverFor(pl)
	}
	p.mu.Unlock()
	if err != nil {
		return yt.Stream{}, err
	}
	if !p.d.roomForSolver(solver, freeNow()) {
		p.d.cardLog("premium %s: too little memory, playing 128 kbps; %s", videoID, p.d.memUse())
		p.mu.Lock()
		p.behind = true
		p.mu.Unlock()
		return yt.Stream{}, yt.ErrNoPlayer
	}
	c, _ := p.d.yt()
	cctx, cancel := context.WithTimeout(ctx, premiumTimeout)
	defer cancel()
	t := time.Now()
	st, err := c.ResolvePremium(cctx, solver, pl, videoID)
	if err == nil {
		p.d.still256(videoID)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	switch {
	case err == nil:
		if p.behind {
			p.behind, p.backAt = false, time.Now()
			p.d.cardLog("premium %s: 256 kbps again", videoID)
		}
		p.fails, p.pauses, p.without, p.lastOK, p.lastErr = 0, 0, 0, time.Now(), ""
		log.Printf("premium %s: 256k in %v", videoID, time.Since(t).Round(time.Millisecond))
	case errors.Is(err, yt.ErrNotPremium):
		p.d.cardLog("premium %s: %s", videoID, plain(err))
		if p.without++; p.without < notPremiumSongs {
			break
		}
		p.without = 0
		p.behind = true
		pause := notPremiumPause
		if !p.lastOK.IsZero() {
			pause = noOfferPause
		}
		p.notPrem = time.Now().Add(pause)
		p.d.cardLog("premium: not asked for again for %v", pause)
		p.lastErr = "YouTube didn't offer 256 kbps: is the account Premium?"
	case ctx.Err() != nil:
		// the player hung up: not the Premium path's fault
	case yt.Offline(err):
		// nor is a Wi-Fi that is gone: the song is tried again (heads.go)
	default:
		p.fails++
		p.behind = true
		p.lastErr = errText(err)
		p.d.cardLog("premium %s: %s", videoID, plain(err))
		if p.fails >= 3 && !time.Now().Before(p.pauseTill) { // not for each song already under way
			pause := failPauses[min(p.pauses, len(failPauses)-1)]
			p.pauses++
			p.pauseTill = time.Now().Add(pause)
			p.d.cardLog("premium: paused for %v", pause)
			if p.solver != nil {
				p.solver.Stop()
				p.solver = nil
			}
		}
		log.Printf("premium %s: %v (falling back to 128k)", videoID, err)
	}
	return st, err
}

// rest ends the solver when no song has needed it for idle; the next one starts it again.
func (p *premium) rest(idle time.Duration) bool {
	p.mu.Lock()
	s := p.solver
	p.mu.Unlock()
	return s != nil && s.Rest(idle)
}

// status is Settings' line for Premium Audio.
func (p *premium) status() string {
	if !p.d.settings().premiumOn() {
		return "Off: 128 kbps"
	}
	if !p.d.signedIn() {
		return "Sign in first"
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	pl, err := p.load()
	switch {
	case errors.Is(err, yt.ErrNoPlayer):
		return "Needs Q2 Sync: sync the card on your PC"
	case err != nil:
		return errText(err)
	case time.Now().Before(p.notPrem):
		return p.lastErr
	case time.Now().Before(p.pauseTill):
		return "Paused after errors: " + p.lastErr
	case p.lastErr != "":
		return "256 kbps, last error: " + p.lastErr
	}
	made, _ := time.Parse(time.RFC3339, pl.Made)
	s := "256 kbps · player " + pl.ID + " from " + ago(made)
	if !made.IsZero() && time.Since(made) > 21*24*time.Hour {
		s += ": sync with Q2 Sync soon"
	}
	return s
}

// newAccount forgets what the last sign-in was refused.
func (p *premium) newAccount() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.fails, p.pauses, p.without, p.pauseTill, p.notPrem, p.lastErr = 0, 0, 0, time.Time{}, time.Time{}, ""
	p.lastOK = time.Time{} // another account may not be Premium
}

// last is when YouTube last gave this sign-in 256 kbps, for the log.
func (p *premium) last() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.lastOK.IsZero() {
		return "no song asked for got 256 kbps since the app started"
	}
	return "a song last got 256 kbps " + time.Since(p.lastOK).Round(time.Second).String() + " before"
}

// back is when 256 kbps last worked again after a trouble: a song made ready before may be at 128 for it.
func (p *premium) back() time.Time { p.mu.Lock(); defer p.mu.Unlock(); return p.backAt }

func (p *premium) stop() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.solver != nil {
		p.solver.Stop()
		p.solver = nil
	}
}
