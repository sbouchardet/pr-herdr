package daemon

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sbouchardet/pr-herdr/internal/poller"
)

// shortDir: unix socket paths are limited to ~104 bytes, t.TempDir() can exceed that.
func shortDir(t *testing.T) Paths {
	t.Helper()
	d, err := os.MkdirTemp("", "prh")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(d) })
	return Paths{Dir: d}
}

type harness struct {
	paths  Paths
	cycles atomic.Int32
	dead   atomic.Bool
	done   chan error
}

func start(t *testing.T) *harness {
	t.Helper()
	h := &harness{paths: shortDir(t), done: make(chan error, 1)}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() {
		h.done <- Serve(ctx, Options{
			Paths:    h.paths,
			Log:      slog.New(slog.NewTextHandler(io.Discard, nil)),
			Interval: func() time.Duration { return time.Hour },
			Alive: func(context.Context) error {
				if h.dead.Load() {
					return errors.New("gone")
				}
				return nil
			},
			Cycle: func(context.Context) (*poller.Result, error) {
				n := h.cycles.Add(1)
				return &poller.Result{At: time.Now(), Tracked: int(n)}, nil
			},
		})
	}()
	c := Client{h.paths}
	for i := 0; ; i++ {
		if _, err := c.Status(context.Background()); err == nil {
			return h
		}
		if i > 100 {
			t.Fatal("daemon didn't come up")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestStatusPollStop(t *testing.T) {
	h := start(t)
	ctx := context.Background()
	c := Client{h.paths}

	st, err := c.Status(ctx)
	if err != nil || st.PID != os.Getpid() || st.LogPath != h.paths.Log() {
		t.Fatalf("status %+v %v", st, err)
	}
	before := h.cycles.Load()
	res, err := c.Poll(ctx)
	if err != nil || h.cycles.Load() != before+1 || res.Tracked != int(before+1) {
		t.Fatalf("poll %+v %v (cycles %d→%d)", res, err, before, h.cycles.Load())
	}
	if err := c.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-h.done; err != nil {
		t.Fatal(err)
	}
	if _, err := c.Status(ctx); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("after stop: %v", err)
	}
}

func TestSingleInstance(t *testing.T) {
	h := start(t)
	err := Serve(context.Background(), Options{Paths: h.paths, Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if !errors.Is(err, ErrAlreadyRunning) {
		t.Fatalf("second daemon: %v", err)
	}
}

func TestExitsWhenHerdrIsGone(t *testing.T) {
	h := start(t)
	h.dead.Store(true)
	if _, err := (Client{h.paths}).Poll(context.Background()); err == nil {
		t.Fatal("poll should report herdr is gone")
	}
	select {
	case err := <-h.done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("daemon kept running after herdr went away")
	}
}

func TestClientNotRunning(t *testing.T) {
	if _, err := (Client{shortDir(t)}).Status(context.Background()); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("got %v", err)
	}
}
