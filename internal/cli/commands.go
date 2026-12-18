package cli

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"runtime/debug"
	"sort"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/sbouchardet/pr-herdr/internal/config"
	"github.com/sbouchardet/pr-herdr/internal/daemon"
	"github.com/sbouchardet/pr-herdr/internal/diff"
	"github.com/sbouchardet/pr-herdr/internal/github"
	"github.com/sbouchardet/pr-herdr/internal/herdr"
	"github.com/sbouchardet/pr-herdr/internal/poller"
	"github.com/sbouchardet/pr-herdr/internal/tracking"
	"github.com/sbouchardet/pr-herdr/internal/tui"
)

func trackCmd(e *env) *cobra.Command {
	var pane string
	c := &cobra.Command{
		Use:   "track <pr>",
		Short: "Track a PR and link it to a pane (default: the current pane)",
		Long: "Track a PR (URL or owner/repo#N) in a pane: its events can prompt the pane's agent\n" +
			"and its status shows as the pane title. Tab and pane names are left alone: the pane\n" +
			"reports the PR as the metadata tokens pr and pr_status, for herdr's sidebar rows.\n" +
			"The repo's agent starts unless one runs in the pane, and start_prompt is sent to\n" +
			"it. In a pane that already tracks another PR, the PR gets a new tab instead, as in\n" +
			"discover.\n" +
			"Requires the daemon to be running.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			key, err := github.ParsePR(args[0])
			if err != nil {
				return err
			}
			if pane == "" {
				pane = os.Getenv("HERDR_PANE_ID")
				if pane == "" {
					return errors.New("not inside a herdr pane: pass --pane ID")
				}
			}
			if err := e.requireDaemon(ctx); err != nil {
				return err
			}
			tr, err := e.newTracking(ctx, stderrLogger(cmd))
			if err != nil {
				return err
			}
			own := pane == os.Getenv("HERDR_PANE_ID")
			res, err := tr.Track(ctx, key, tracking.Target{PaneID: pane, Session: callerSession(), DeferAgent: own})
			if err != nil {
				return err
			}
			if res.AgentDeferred {
				log, err := e.detach("track", "brief", key, "--pane", pane)
				if err != nil {
					return fmt.Errorf("tracking %s in pane %s, but launching its agent failed: %w", key, res.Location, err)
				}
				fmt.Fprintf(e.stdout, "tracking %s in pane %s; its agent starts once this command exits (log: %s)\n", key, res.Location, log)
				return nil
			}
			switch {
			case res.AlreadyTracked:
				fmt.Fprintf(e.stdout, "%s is already tracked in pane %s\n", key, res.Location)
			case res.OpenedTab:
				fmt.Fprintf(e.stdout, "this pane tracks another PR: tracking %s in a new tab, pane %s\n", key, res.Location)
			default:
				fmt.Fprintf(e.stdout, "tracking %s in pane %s\n", key, res.Location)
			}
			return nil
		},
	}
	c.Flags().StringVar(&pane, "pane", "", "pane id (default: $HERDR_PANE_ID)")
	c.AddCommand(trackBriefCmd(e))
	return c
}

const (
	paneFreeTimeout = 60 * time.Second
	paneFreePoll    = 500 * time.Millisecond
)

// trackBriefCmd is what `track` launches detached when it links the PR to its own
// pane: it starts the agent and sends start_prompt once the pane's shell is free.
// Hidden: not for direct use.
func trackBriefCmd(e *env) *cobra.Command {
	var pane string
	c := &cobra.Command{
		Use:    "brief <pr>",
		Hidden: true,
		Args:   cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, key := cmd.Context(), args[0]
			log := slog.New(slog.NewTextHandler(os.Stderr, nil))
			tr, err := e.newTracking(ctx, log)
			if err == nil {
				to := tracking.Target{PaneID: pane, Session: callerSession()}
				err = whilePaneBusy(ctx, paneFreeTimeout, paneFreePoll, func() error {
					_, err := tr.StartAgent(ctx, key, to)
					return err
				})
			}
			if err != nil {
				log.Error("track.brief-failed", "pr", key, "pane", pane, "err", err)
				_ = e.herdr.Notify(ctx, "PR Herdr", fmt.Sprintf("%s: %v", key, err))
				return err
			}
			log.Info("track.briefed", "pr", key, "pane", pane)
			return nil
		},
	}
	c.Flags().StringVar(&pane, "pane", "", "pane the PR is tracked in")
	_ = c.MarkFlagRequired("pane")
	return c
}

func whilePaneBusy(ctx context.Context, timeout, poll time.Duration, try func() error) error {
	deadline := time.After(timeout)
	for {
		err := try()
		if !errors.Is(err, herdr.ErrPaneBusy) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline:
			return fmt.Errorf("the pane's shell wasn't free within %s: %w", timeout, err)
		case <-time.After(poll):
		}
	}
}

func untrackCmd(e *env) *cobra.Command {
	var pane string
	c := &cobra.Command{
		Use:   "untrack [pr]",
		Short: "Stop tracking a PR, or every PR linked to a pane; the pane stays open",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			sel := tracking.Selection{PaneID: pane, Session: callerSession()}
			if len(args) == 1 {
				k, err := github.ParsePR(args[0])
				if err != nil {
					return err
				}
				sel = tracking.Selection{Key: k}
			} else if sel.PaneID == "" {
				sel.PaneID = os.Getenv("HERDR_PANE_ID")
				if sel.PaneID == "" {
					return errors.New("give a PR, or --pane ID (or run it inside a herdr pane)")
				}
			}
			removed, err := e.untracker(stderrLogger(cmd)).Untrack(cmd.Context(), sel)
			if err != nil {
				return err
			}
			if len(removed) == 0 {
				fmt.Fprintln(e.stdout, "nothing to untrack")
			}
			for _, k := range removed {
				fmt.Fprintln(e.stdout, "untracked", k)
			}
			return nil
		},
	}
	c.Flags().StringVar(&pane, "pane", "", "untrack every PR linked to this pane")
	return c
}

func discoverCmd(e *env) *cobra.Command {
	var ui bool
	c := &cobra.Command{
		Use:   "discover",
		Short: "Pick, in a herdr popup, which PRs the [discover] searches found to track",
		Long: "Open the discover popup in herdr: it lists the PRs the [discover] queries find,\n" +
			"marks the ones already tracked, and tracks the ones you check, each in a new tab\n" +
			"set by [defaults] and [[repos]]. --ui draws the screen in this terminal instead.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			if !ui {
				if err := e.herdr.Ping(ctx); err != nil {
					return fmt.Errorf("%w: run it inside herdr, or pass --ui to draw it here", err)
				}
				return e.herdr.OpenPluginPane(ctx, config.PluginID, "discover")
			}
			log, closeLog, err := e.discoverLog()
			if err != nil {
				return err
			}
			defer closeLog()
			d, t := e.discoverPorts(ctx, log)
			return tui.RunDiscover(ctx, d, t)
		},
	}
	c.Flags().BoolVar(&ui, "ui", false, "draw the screen in this terminal (what the herdr popup runs)")
	return c
}

func listCmd(e *env) *cobra.Command {
	var asJSON bool
	c := &cobra.Command{
		Use:   "list",
		Short: "List tracked PRs (all panes)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			st, err := e.store.Read()
			if err != nil {
				return err
			}
			if asJSON {
				enc := json.NewEncoder(e.stdout)
				enc.SetIndent("", "  ")
				return enc.Encode(st.PRs)
			}
			if len(st.PRs) == 0 {
				fmt.Fprintln(e.stdout, "no PRs tracked")
				return nil
			}
			keys := make([]string, 0, len(st.PRs))
			for k := range st.PRs {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			tw := tabwriter.NewWriter(e.stdout, 0, 4, 2, ' ', 0)
			fmt.Fprintln(tw, "PR\tPANE\tSOURCE\tSTATUS")
			for _, k := range keys {
				entry := st.PRs[k]
				status := "(not polled yet)"
				if entry.Snapshot != nil {
					status = diff.StatusLine(*entry.Snapshot)
				}
				pane := entry.PaneID
				if pane != "" && entry.Session != "" {
					pane = entry.Session + "/" + pane
				}
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", k, orDash(pane), entry.Source, status)
			}
			return tw.Flush()
		},
	}
	c.Flags().BoolVar(&asJSON, "json", false, "print as JSON")
	return c
}

func pollCmd(e *env) *cobra.Command {
	var dryRun bool
	c := &cobra.Command{
		Use:   "poll",
		Short: "Ask the daemon for an immediate poll cycle and show what happened",
		Long: "Ask the daemon to poll now and print the events and actions of that cycle.\n" +
			"With --dry-run, poll GitHub here instead and show what would be done, without\n" +
			"running any action or saving state (works without the daemon).",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			if dryRun {
				p, err := e.newPoller(ctx, discardLogger())
				if err != nil {
					return err
				}
				res, err := p.Cycle(ctx, true)
				if err != nil {
					return err
				}
				printResult(e, res)
				return nil
			}
			res, err := daemon.Client{Paths: e.paths}.Poll(ctx)
			if errors.Is(err, daemon.ErrNotRunning) {
				return &ExitError{Code: 1, Message: "the daemon is not running; nothing was polled. Start it with `pr-herdr daemon start`, or use `pr-herdr poll --dry-run` to see what it would do."}
			}
			if err != nil {
				return err
			}
			printResult(e, res)
			return nil
		},
	}
	c.Flags().BoolVar(&dryRun, "dry-run", false, "show what would be done; run no action, save nothing")
	return c
}

func printResult(e *env, res *poller.Result) {
	w := e.stdout
	if res.DryRun {
		fmt.Fprintln(w, "dry run: no action was executed and nothing was saved")
	}
	fmt.Fprintf(w, "%d PR(s) tracked, %d event(s)\n", res.Tracked, len(res.Events))
	for _, ev := range res.Events {
		fmt.Fprintf(w, "\n%-26s %s\n", ev.Kind, ev.Summary)
		for _, a := range res.Actions {
			if a.Event != ev {
				continue
			}
			prefix := "  →"
			if res.DryRun {
				prefix = "  would"
			}
			line := fmt.Sprintf("%s %s", prefix, a.Describe())
			if a.Error != "" {
				line += "  [failed: " + a.Error + "]"
			}
			fmt.Fprintln(w, line)
		}
	}
	for _, err := range res.Errors {
		fmt.Fprintln(w, "error:", err)
	}
}

func daemonCmd(e *env) *cobra.Command {
	c := &cobra.Command{Use: "daemon", Short: "Manage the background poller"}
	c.AddCommand(
		&cobra.Command{
			Use:   "start",
			Short: "Start the daemon in the background (no-op if already running)",
			Args:  cobra.NoArgs,
			RunE: func(cmd *cobra.Command, args []string) error {
				ctx := cmd.Context()
				if err := e.herdr.Ping(ctx); err != nil {
					return fmt.Errorf("%w; the daemon only runs alongside herdr", err)
				}
				exe, err := os.Executable()
				if err != nil {
					return err
				}
				st, already, err := daemon.Start(ctx, e.paths, exe)
				if err != nil {
					return err
				}
				if already {
					fmt.Fprintf(e.stdout, "already running (pid %d)\n", st.PID)
				} else {
					fmt.Fprintf(e.stdout, "started (pid %d), log: %s\n", st.PID, st.LogPath)
				}
				return nil
			},
		},
		&cobra.Command{
			Use:   "stop",
			Short: "Stop the daemon",
			Args:  cobra.NoArgs,
			RunE: func(cmd *cobra.Command, args []string) error {
				err := daemon.Client{Paths: e.paths}.Stop(cmd.Context())
				if errors.Is(err, daemon.ErrNotRunning) {
					fmt.Fprintln(e.stdout, "not running")
					return nil
				}
				if err != nil {
					return err
				}
				fmt.Fprintln(e.stdout, "stopped")
				return nil
			},
		},
		&cobra.Command{
			Use:   "status",
			Short: "Show whether the daemon is running (exit code 1 if not)",
			Args:  cobra.NoArgs,
			RunE: func(cmd *cobra.Command, args []string) error {
				st, err := daemon.Client{Paths: e.paths}.Status(cmd.Context())
				if errors.Is(err, daemon.ErrNotRunning) {
					fmt.Fprintln(e.stdout, "not running")
					return &ExitError{Code: 1}
				}
				if err != nil {
					return err
				}
				fmt.Fprintf(e.stdout, "running (pid %d) since %s, every %s\n", st.PID, st.StartedAt.Format(time.DateTime), st.Interval)
				if lc := st.LastCycle; lc != nil {
					fmt.Fprintf(e.stdout, "last cycle: %s, %d PR(s), %d event(s), %d error(s)\n",
						lc.At.Format(time.DateTime), lc.Tracked, len(lc.Events), len(lc.Errors))
				} else {
					fmt.Fprintln(e.stdout, "last cycle: none yet")
				}
				fmt.Fprintln(e.stdout, "log:", st.LogPath)
				return nil
			},
		},
		serveCmd(e),
	)
	return c
}

// serveCmd is what `daemon start` launches detached. Hidden: not for direct use.
func serveCmd(e *env) *cobra.Command {
	return &cobra.Command{
		Use:    "serve",
		Hidden: true,
		Args:   cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			log := slog.New(slog.NewTextHandler(os.Stderr, nil)) // stderr is daemon.log
			ctx, stop := signal.NotifyContext(cmd.Context(), syscall.SIGTERM, syscall.SIGINT)
			defer stop()
			interval := 120 * time.Second
			if cfg, err := config.Load(ctx); err == nil { // so status is right before the first cycle
				interval = cfg.Interval
			}
			refreshed := false // the first cycle reports every pane's metadata
			err := daemon.Serve(ctx, daemon.Options{
				Paths:    e.paths,
				Log:      log,
				Alive:    e.herdr.Ping,
				Interval: func() time.Duration { return interval },
				Cycle: func(ctx context.Context) (*poller.Result, error) {
					p, err := e.newPoller(ctx, log) // config re-read every cycle
					if err != nil {
						return nil, err
					}
					interval = p.Cfg.Interval
					p.RefreshAll = !refreshed
					res, err := p.Cycle(ctx, false)
					if err == nil {
						refreshed = true
					}
					return res, err
				},
			})
			if errors.Is(err, daemon.ErrAlreadyRunning) {
				return nil
			}
			return err
		},
	}
}

func eventsCmd(e *env) *cobra.Command {
	return &cobra.Command{
		Use:   "events",
		Short: "List the event kinds usable in config rules",
		Args:  cobra.NoArgs,
		Run: func(cmd *cobra.Command, args []string) {
			fmt.Fprintln(e.stdout, strings.Join(diff.Kinds, "\n"))
		},
	}
}

func versionCmd(e *env) *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print the version",
		Args:  cobra.NoArgs,
		Run: func(cmd *cobra.Command, args []string) {
			v := Version
			if bi, ok := debug.ReadBuildInfo(); ok && v == "dev" && bi.Main.Version != "" && bi.Main.Version != "(devel)" {
				v = bi.Main.Version
			}
			fmt.Fprintln(e.stdout, "pr-herdr", v)
		},
	}
}

// actionCmd holds entry points called by herdr plugin actions. Hidden.
func actionCmd(e *env) *cobra.Command {
	c := &cobra.Command{Use: "action", Hidden: true, Short: "Entry points for herdr plugin actions"}
	c.AddCommand(&cobra.Command{
		Use:   "untrack",
		Short: "Untrack every PR linked to the pane the action was invoked from",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			pane := os.Getenv("HERDR_PANE_ID")
			if pane == "" {
				return errors.New("HERDR_PANE_ID not set (run from a herdr action)")
			}
			sel := tracking.Selection{PaneID: pane, Session: callerSession()}
			removed, err := e.untracker(stderrLogger(cmd)).Untrack(cmd.Context(), sel)
			if err != nil {
				return err
			}
			body := "Nothing was tracked in this pane"
			if len(removed) > 0 {
				body = "Stopped tracking " + strings.Join(removed, ", ")
			}
			return e.herdr.Notify(cmd.Context(), "PR Herdr", body)
		},
	})
	return c
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func callerSession() string {
	return cmp.Or(os.Getenv("HERDR_SESSION"), config.DefaultSession)
}
