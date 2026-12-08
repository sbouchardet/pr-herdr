// Package cli defines the pr-herdr commands.
package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/sbouchardet/pr-herdr/internal/config"
	"github.com/sbouchardet/pr-herdr/internal/daemon"
	"github.com/sbouchardet/pr-herdr/internal/github"
	"github.com/sbouchardet/pr-herdr/internal/herdr"
	"github.com/sbouchardet/pr-herdr/internal/notify"
	"github.com/sbouchardet/pr-herdr/internal/poller"
	"github.com/sbouchardet/pr-herdr/internal/rules"
	"github.com/sbouchardet/pr-herdr/internal/state"
	"github.com/sbouchardet/pr-herdr/internal/tracking"
)

// Version is set at build time with -ldflags "-X github.com/sbouchardet/pr-herdr/internal/cli.Version=…".
var Version = "dev"

// ExitError carries a specific exit code; Message may be empty (already printed).
type ExitError struct {
	Code    int
	Message string
}

func (e *ExitError) Error() string { return e.Message }

// env bundles the services commands use; tests replace fields.
type env struct {
	herdr  herdr.Client
	store  state.Store
	paths  daemon.Paths
	stdout io.Writer
}

func newEnv() *env {
	dir := config.StateDir()
	return &env{
		herdr:  herdr.CLI{},
		store:  state.Store{Dir: dir},
		paths:  daemon.Paths{Dir: dir},
		stdout: os.Stdout,
	}
}

// Main runs the CLI and returns the process exit code.
func Main(args []string) int {
	root := NewRoot(newEnv())
	root.SetArgs(args)
	err := root.ExecuteContext(context.Background())
	if err == nil {
		return 0
	}
	var ee *ExitError
	if errors.As(err, &ee) {
		if ee.Message != "" {
			fmt.Fprintln(os.Stderr, "pr-herdr:", ee.Message)
		}
		return ee.Code
	}
	fmt.Fprintln(os.Stderr, "pr-herdr:", err)
	return 1
}

// NewRoot builds the command tree.
func NewRoot(e *env) *cobra.Command {
	root := &cobra.Command{
		Use:           "pr-herdr",
		Short:         "Watch your GitHub PRs and notify or prompt the herdr pane tracking each one",
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.SetOut(e.stdout)
	root.CompletionOptions.DisableDefaultCmd = true // not in the agreed command set
	root.AddCommand(
		trackCmd(e), untrackCmd(e), discoverCmd(e), listCmd(e),
		pollCmd(e), daemonCmd(e),
		eventsCmd(e), doctorCmd(e), versionCmd(e),
		actionCmd(e),
	)
	return root
}

// newPoller wires a poller (and its executor) from the current config.
func (e *env) newPoller(ctx context.Context, log *slog.Logger) (*poller.Poller, error) {
	cfg, err := config.Load(ctx)
	if err != nil {
		return nil, err
	}
	gh, err := github.New(cfg.Token, cfg.GitHubAPI)
	if err != nil {
		return nil, err
	}
	names := append([]string{}, cfg.Notifiers...)
	for _, r := range cfg.AllRules() {
		names = append(names, r.Notifiers...)
	}
	notifiers, err := notify.Build(names, notify.Deps{Herdr: e.herdr})
	if err != nil {
		return nil, err
	}
	return &poller.Poller{
		Cfg:   cfg,
		GH:    gh,
		Herdr: e.herdr,
		Store: e.store,
		Log:   log,
		Exec: &rules.Executor{
			Notifiers:        notifiers,
			DefaultNotifiers: cfg.Notifiers,
			Herdr:            e.herdr,
			Log:              log,
		},
	}, nil
}

// newTracking wires the tracking core from the current config.
func (e *env) newTracking(ctx context.Context, log *slog.Logger) (*tracking.Tracking, error) {
	cfg, err := config.Load(ctx)
	if err != nil {
		return nil, err
	}
	gh, err := github.New(cfg.Token, cfg.GitHubAPI)
	if err != nil {
		return nil, err
	}
	return &tracking.Tracking{Cfg: cfg, GH: gh, Store: e.store, Panes: herdr.Panes{Client: e.herdr}, Log: log}, nil
}

// discoverPorts wires the discover screen's use cases from the current config.
// A setup error comes back from every call, so the screen shows it instead of
// the popup closing at once.
func (e *env) discoverPorts(ctx context.Context, log *slog.Logger) (tracking.Discoverer, tracking.Tracker) {
	t, err := e.newTracking(ctx, log)
	if err != nil {
		return failedSetup{err}, failedSetup{err}
	}
	return &tracking.Discovery{Cfg: t.Cfg, GH: t.GH, Store: e.store}, t
}

type failedSetup struct{ err error }

func (f failedSetup) Suggest(context.Context) ([]tracking.Suggestion, error) { return nil, f.err }

func (f failedSetup) Track(context.Context, string, tracking.Target) (tracking.TrackResult, error) {
	return tracking.TrackResult{}, f.err
}

// discoverLog is where the discover screen logs: stderr would draw over it.
func (e *env) discoverLog() (*slog.Logger, func(), error) {
	if err := os.MkdirAll(e.paths.Dir, 0o755); err != nil {
		return nil, nil, err
	}
	f, err := os.OpenFile(filepath.Join(e.paths.Dir, "discover.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, nil, err
	}
	return slog.New(slog.NewTextHandler(f, nil)), func() { _ = f.Close() }, nil
}

// detach runs the binary with args in a new session, its output appended to
// track.log, and returns that log's path without waiting.
func (e *env) detach(args ...string) (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(e.paths.Dir, 0o755); err != nil {
		return "", err
	}
	path := filepath.Join(e.paths.Dir, "track.log")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	cmd := exec.Command(exe, args...)
	cmd.Stdout, cmd.Stderr = f, f
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return "", err
	}
	return path, cmd.Process.Release()
}

// untracker wires a Tracker for Untrack only, which needs neither the config
// nor GitHub, so untrack works without a token.
func (e *env) untracker(log *slog.Logger) tracking.Untracker {
	return &tracking.Tracking{Store: e.store, Panes: herdr.Panes{Client: e.herdr}, Log: log}
}

func (e *env) requireDaemon(ctx context.Context) error {
	if _, err := (daemon.Client{Paths: e.paths}).Status(ctx); err != nil {
		if errors.Is(err, daemon.ErrNotRunning) {
			return &ExitError{Code: 1, Message: "the daemon is not running, and pr-herdr only works with it running. Start it with `pr-herdr daemon start`."}
		}
		return err
	}
	return nil
}

func discardLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func stderrLogger(cmd *cobra.Command) *slog.Logger {
	return slog.New(slog.NewTextHandler(cmd.ErrOrStderr(), &slog.HandlerOptions{Level: slog.LevelWarn}))
}
