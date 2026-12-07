// Package daemon is the background poller and its control channel.
//
// Lifecycle: `daemon start` re-executes the binary as `daemon serve` in a new
// session (Go can't fork safely), detached, logging to daemon.log. A flock on
// daemon.lock guarantees one daemon per state dir. The daemon listens on
// daemon.sock (newline-delimited JSON) for status / poll / stop; "is the daemon
// running?" means "does daemon.sock answer?". Before every cycle it pings herdr
// and exits if herdr is gone.
package daemon

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/sbouchardet/pr-herdr/internal/poller"
)

// Paths of the daemon's files inside the state dir.
type Paths struct{ Dir string }

// Socket is the control socket.
func (p Paths) Socket() string { return filepath.Join(p.Dir, "daemon.sock") }

// Lock is held by the running daemon for its whole life.
func (p Paths) Lock() string { return filepath.Join(p.Dir, "daemon.lock") }

// Log is where the detached daemon writes.
func (p Paths) Log() string { return filepath.Join(p.Dir, "daemon.log") }

// ErrNotRunning is returned by the client when nothing answers on the socket.
var ErrNotRunning = errors.New("the pr-herdr daemon is not running (start it with `pr-herdr daemon start`)")

// ErrAlreadyRunning is returned by Serve when another daemon holds the lock.
var ErrAlreadyRunning = errors.New("the pr-herdr daemon is already running")

// Status is what the daemon reports.
type Status struct {
	PID       int            `json:"pid"`
	StartedAt time.Time      `json:"started_at"`
	Interval  string         `json:"interval"`
	LogPath   string         `json:"log_path"`
	LastCycle *poller.Result `json:"last_cycle,omitempty"`
}

type request struct {
	Cmd string `json:"cmd"` // status | poll | stop
}

type response struct {
	OK     bool           `json:"ok"`
	Error  string         `json:"error,omitempty"`
	Status *Status        `json:"status,omitempty"`
	Result *poller.Result `json:"result,omitempty"`
}

// Options wire the daemon to the rest of the program.
type Options struct {
	Paths    Paths
	Interval func() time.Duration            // re-read each cycle
	Alive    func(ctx context.Context) error // herdr ping; error stops the daemon
	Cycle    func(ctx context.Context) (*poller.Result, error)
	Log      *slog.Logger
}

type cycleReq struct{ reply chan response }

// Serve runs the daemon until ctx is cancelled, a stop request arrives, or herdr goes away.
func Serve(ctx context.Context, o Options) error {
	if err := os.MkdirAll(o.Paths.Dir, 0o755); err != nil {
		return err
	}
	lock, err := os.OpenFile(o.Paths.Lock(), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return err
	}
	defer func() { _ = lock.Close() }()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return ErrAlreadyRunning
	}
	_ = os.Remove(o.Paths.Socket()) // stale socket from a crashed daemon; we hold the lock
	ln, err := net.Listen("unix", o.Paths.Socket())
	if err != nil {
		return err
	}
	defer func() { _ = ln.Close(); _ = os.Remove(o.Paths.Socket()) }()

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var mu sync.Mutex
	status := Status{PID: os.Getpid(), StartedAt: time.Now(), LogPath: o.Paths.Log(), Interval: o.Interval().String()}
	cycles := make(chan cycleReq)

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go handle(ctx, conn, cancel, cycles, func() Status { mu.Lock(); defer mu.Unlock(); return status })
		}
	}()

	o.Log.Info("daemon started", "pid", status.PID)
	defer o.Log.Info("daemon stopped")
	timer := time.NewTimer(0) // first cycle right away
	defer timer.Stop()
	for {
		var reply chan response
		select {
		case <-ctx.Done():
			return nil
		case <-timer.C:
		case req := <-cycles:
			reply = req.reply
		}
		if err := o.Alive(ctx); err != nil {
			o.Log.Info("herdr is gone; exiting", "err", err)
			if reply != nil {
				reply <- response{Error: "herdr is not responding; the daemon is exiting"}
			}
			return nil
		}
		res, err := o.Cycle(ctx)
		if err != nil {
			o.Log.Error("cycle failed", "err", err)
		} else {
			mu.Lock()
			status.LastCycle = res
			mu.Unlock()
		}
		if reply != nil {
			if err != nil {
				reply <- response{Error: err.Error()}
			} else {
				reply <- response{OK: true, Result: res}
			}
		}
		interval := o.Interval()
		mu.Lock()
		status.Interval = interval.String()
		mu.Unlock()
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		timer.Reset(interval)
	}
}

func handle(ctx context.Context, conn net.Conn, stop context.CancelFunc, cycles chan<- cycleReq, status func() Status) {
	defer func() { _ = conn.Close() }()
	var req request
	line, err := bufio.NewReader(conn).ReadBytes('\n')
	if err == nil {
		err = json.Unmarshal(line, &req)
	}
	var resp response
	switch {
	case err != nil:
		resp = response{Error: "bad request: " + err.Error()}
	case req.Cmd == "status":
		s := status()
		resp = response{OK: true, Status: &s}
	case req.Cmd == "stop":
		stop()
		resp = response{OK: true}
	case req.Cmd == "poll":
		reply := make(chan response, 1)
		select {
		case cycles <- cycleReq{reply}:
			select {
			case resp = <-reply:
			case <-ctx.Done():
				resp = response{Error: "daemon stopped"}
			}
		case <-ctx.Done():
			resp = response{Error: "daemon stopped"}
		}
	default:
		resp = response{Error: fmt.Sprintf("unknown command %q", req.Cmd)}
	}
	_ = json.NewEncoder(conn).Encode(resp)
}

// Client talks to a running daemon.
type Client struct{ Paths Paths }

func (c Client) call(ctx context.Context, cmd string, timeout time.Duration) (*response, error) {
	d := net.Dialer{Timeout: 2 * time.Second}
	conn, err := d.DialContext(ctx, "unix", c.Paths.Socket())
	if err != nil {
		return nil, ErrNotRunning
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(timeout))
	if err := json.NewEncoder(conn).Encode(request{Cmd: cmd}); err != nil {
		return nil, err
	}
	var resp response
	if err := json.NewDecoder(conn).Decode(&resp); err != nil {
		return nil, fmt.Errorf("daemon: %w", err)
	}
	if !resp.OK {
		return nil, errors.New(resp.Error)
	}
	return &resp, nil
}

// Status returns the daemon's status, or ErrNotRunning.
func (c Client) Status(ctx context.Context) (*Status, error) {
	resp, err := c.call(ctx, "status", 5*time.Second)
	if err != nil {
		return nil, err
	}
	return resp.Status, nil
}

// Poll asks the daemon for an immediate cycle and waits for its result.
func (c Client) Poll(ctx context.Context) (*poller.Result, error) {
	resp, err := c.call(ctx, "poll", 5*time.Minute)
	if err != nil {
		return nil, err
	}
	return resp.Result, nil
}

// Stop asks the daemon to exit.
func (c Client) Stop(ctx context.Context) error {
	_, err := c.call(ctx, "stop", 5*time.Second)
	return err
}

// Start launches `<exe> daemon serve` detached and waits until it answers.
// Returns the status of the (new or already running) daemon.
func Start(ctx context.Context, p Paths, exe string) (st *Status, alreadyRunning bool, err error) {
	c := Client{p}
	if st, err := c.Status(ctx); err == nil {
		return st, true, nil
	}
	if err := os.MkdirAll(p.Dir, 0o755); err != nil {
		return nil, false, err
	}
	logf, err := os.OpenFile(p.Log(), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = logf.Close() }()
	cmd := exec.Command(exe, "daemon", "serve")
	cmd.Stdout, cmd.Stderr = logf, logf
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return nil, false, err
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	deadline := time.After(10 * time.Second)
	for {
		if st, err := c.Status(ctx); err == nil {
			_ = cmd.Process.Release()
			return st, false, nil
		}
		select {
		case err := <-exited:
			return nil, false, fmt.Errorf("daemon exited during startup (%v); see %s", err, p.Log())
		case <-deadline:
			return nil, false, fmt.Errorf("daemon didn't answer within 10s; see %s", p.Log())
		case <-time.After(100 * time.Millisecond):
		}
	}
}
