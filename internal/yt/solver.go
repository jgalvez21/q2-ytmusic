package yt

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"sync"
	"syscall"
	"time"
)

// Solver runs QuickJS with serve.js and a prepared player (player.qbc) as a process that lives
// while songs are being played: the player is loaded once (12 MB of heap on the Q2) and each URL's
// challenges are then answered at once. The process gets a heap limit, the kernel's OOM killer
// is told to take it before anything else (the Q2 has 128 MB and no swap), it dies with the app,
// and it ends after IdleAfter without a request.
type Solver struct {
	QJS, Script, Player string
	MemKB               int           // QuickJS's heap limit (--memory-limit)
	IdleAfter           time.Duration // 0: 15 minutes
	LoadTimeout         time.Duration // 0: 60 s for the player to load

	mu     sync.Mutex
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	lines  chan string
	nextID int
	idle   *time.Timer
	used   time.Time // the last answer or start
}

type solveReq struct {
	ID  int      `json:"id"`
	N   []string `json:"n,omitempty"`
	Sig []string `json:"sig,omitempty"`
}

type solveResp struct {
	ID    int               `json:"id"`
	N     map[string]string `json:"n"`
	Sig   map[string]string `json:"sig"`
	Error string            `json:"error"`
}

// Solve answers n values and signatures. It starts the process if it isn't running.
func (s *Solver) Solve(ctx context.Context, n, sig []string) (map[string]string, map[string]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cmd == nil {
		if err := s.start(ctx); err != nil {
			return nil, nil, err
		}
	}
	s.touch()
	defer func() { s.used = time.Now() }()
	s.nextID++
	req, _ := json.Marshal(solveReq{ID: s.nextID, N: n, Sig: sig})
	if _, err := s.stdin.Write(append(req, '\n')); err != nil {
		s.stopLocked()
		return nil, nil, fmt.Errorf("solver gone: %w", err)
	}
	for {
		line, err := s.read(ctx, 20*time.Second)
		if err != nil {
			s.stopLocked()
			return nil, nil, err
		}
		var r solveResp
		if json.Unmarshal([]byte(line), &r) != nil || r.ID != s.nextID {
			continue // a stray line: not this request's answer
		}
		if r.Error != "" {
			return nil, nil, errors.New(r.Error)
		}
		return r.N, r.Sig, nil
	}
}

func (s *Solver) start(ctx context.Context) error {
	mem := s.MemKB
	if mem <= 0 {
		mem = 24 << 10
	}
	// The shell sets this process's oom_score_adj before it becomes QuickJS, so the OOM killer
	// takes the solver rather than the Q2's player.
	cmd := exec.Command("/bin/sh", "-c", `echo 1000 >/proc/self/oom_score_adj 2>/dev/null; exec "$@"`, "sh",
		s.QJS, "--memory-limit", fmt.Sprint(mem), s.Script, s.Player)
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	var stderr limitedBuffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("solver: %w", err)
	}
	// the sound goes first: the player, and the encoder for Bluetooth headphones
	syscall.Setpriority(syscall.PRIO_PROCESS, cmd.Process.Pid, 10)
	lines := make(chan string, 4)
	go func() {
		sc := bufio.NewScanner(stdout)
		sc.Buffer(make([]byte, 64<<10), 1<<20)
		for sc.Scan() {
			lines <- sc.Text()
		}
		close(lines)
		cmd.Wait()
	}()
	s.cmd, s.stdin, s.lines = cmd, stdin, lines
	wait := s.LoadTimeout
	if wait <= 0 {
		wait = 60 * time.Second
	}
	line, err := s.read(ctx, wait)
	if err != nil {
		s.stopLocked()
		if msg := stderr.String(); msg != "" {
			return fmt.Errorf("solver didn't start: %s", msg)
		}
		return fmt.Errorf("solver didn't start: %w", err)
	}
	var ready struct {
		Ready  bool `json:"ready"`
		N, Sig bool
	}
	if json.Unmarshal([]byte(line), &ready) != nil || !ready.Ready || !ready.N || !ready.Sig {
		s.stopLocked()
		return fmt.Errorf("solver couldn't find the player's functions: %s", line)
	}
	return nil
}

func (s *Solver) read(ctx context.Context, timeout time.Duration) (string, error) {
	t := time.NewTimer(timeout)
	defer t.Stop()
	select {
	case line, ok := <-s.lines:
		if !ok {
			return "", errors.New("solver ended")
		}
		return line, nil
	case <-t.C:
		return "", errors.New("solver didn't answer in time")
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func (s *Solver) touch() {
	after := s.IdleAfter
	if after <= 0 {
		after = 15 * time.Minute
	}
	if s.idle != nil {
		s.idle.Stop()
	}
	s.idle = time.AfterFunc(after, func() { s.Stop() })
}

// Stop ends the process; the next Solve starts it again.
func (s *Solver) Stop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stopLocked()
}

func (s *Solver) stopLocked() {
	if s.idle != nil {
		s.idle.Stop()
		s.idle = nil
	}
	if s.cmd == nil {
		return
	}
	s.stdin.Close()
	if s.cmd.Process != nil {
		s.cmd.Process.Kill()
	}
	s.cmd, s.stdin, s.lines = nil, nil, nil
}

// Rest ends the process if nothing has asked it for idle, and says whether it did.
func (s *Solver) Rest(idle time.Duration) bool {
	if !s.mu.TryLock() {
		return false // it is answering
	}
	defer s.mu.Unlock()
	if s.cmd == nil || time.Since(s.used) < idle {
		return false
	}
	s.stopLocked()
	return true
}

// Running is whether the process is up.
func (s *Solver) Running() bool { s.mu.Lock(); defer s.mu.Unlock(); return s.cmd != nil }

type limitedBuffer struct {
	mu sync.Mutex
	b  []byte
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if room := 2048 - len(l.b); room > 0 {
		if len(p) < room {
			room = len(p)
		}
		l.b = append(l.b, p[:room]...)
	}
	return len(p), nil
}

func (l *limitedBuffer) String() string { l.mu.Lock(); defer l.mu.Unlock(); return string(l.b) }
