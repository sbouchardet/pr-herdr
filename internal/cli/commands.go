package cli

import (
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
	"github.com/sbouchardet/pr-herdr/internal/poller"
	"github.com/sbouchardet/pr-herdr/internal/state"
)

func trackCmd(e *env) *cobra.Command {
	var pane string
	var noPane bool
	c := &cobra.Command{
		Use:   "track <pr>",
		Short: "Track a PR and link it to a pane (default: the current pane)",
		Long: "Track a PR (URL or owner/repo#N). Linked PRs can prompt the pane's agent and show\n" +
			"their status as the pane title; --no-pane tracks it for notifications only.\n" +
			"A pane can track several PRs. Requires the daemon to be running.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			key, err := github.ParsePR(args[0])
			if err != nil {
				return err
			}
			var session string
			if !noPane && pane == "" {
				pane = os.Getenv("HERDR_PANE_ID")
				if pane == "" {
					return errors.New("not inside a herdr pane: pass --pane ID or --no-pane")
				}
				if s := os.Getenv("HERDR_SESSION"); s != "default" {
					session = s
				}
			}
			if err := e.requireDaemon(ctx); err != nil {
				return err
			}
			cfg, err := config.Load(ctx)
			if err != nil {
				return err
			}
			var snap *github.Snapshot
			if gh, err := github.New(cfg.Token, cfg.GitHubAPI); err != nil {
				return err
			} else if snap, err = gh.FetchPR(ctx, key); err != nil {
				return err
			} else if snap == nil {
				return fmt.Errorf("%s not found (or no access with your GitHub token)", key)
			} else if snap.State != "OPEN" {
				return fmt.Errorf("%s is %s; only open PRs can be tracked", key, strings.ToLower(snap.State))
			}
			err = e.store.Update(func(st *state.State) error {
				entry, ok := st.PRs[key]
				if !ok {
					entry = &state.Entry{Snapshot: snap} // baseline: first events come from the next change
					st.PRs[key] = entry
				}
				entry.Source = state.SourceManual
				entry.PaneID = pane
				entry.Session = session
				entry.Placed = true // tracked by hand: never open a tab for it
				entry.PaneTitle = ""
				if pane != "" {
					entry.PaneTitle = diff.StatusLine(*snap)
				}
				return nil
			})
			if err != nil {
				return err
			}
			if pane != "" {
				if err := e.herdr.In(session).SetPaneTitle(ctx, pane, diff.StatusLine(*snap)); err != nil {
					fmt.Fprintln(cmd.ErrOrStderr(), "warning: could not set the pane title:", err)
				}
				fmt.Fprintf(e.stdout, "tracking %s in pane %s (%s)\n", key, pane, diff.StatusLine(*snap))
			} else {
				fmt.Fprintf(e.stdout, "tracking %s, notifications only (%s)\n", key, diff.StatusLine(*snap))
			}
			return nil
		},
	}
	c.Flags().StringVar(&pane, "pane", "", "pane id (default: $HERDR_PANE_ID)")
	c.Flags().BoolVar(&noPane, "no-pane", false, "track without a pane (notifications only)")
	c.MarkFlagsMutuallyExclusive("pane", "no-pane")
	return c
}

func untrackCmd(e *env) *cobra.Command {
	var pane string
	c := &cobra.Command{
		Use:   "untrack [pr]",
		Short: "Stop tracking a PR, or every PR linked to a pane",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var key string
			if len(args) == 1 {
				k, err := github.ParsePR(args[0])
				if err != nil {
					return err
				}
				key = k
			} else if pane == "" {
				pane = os.Getenv("HERDR_PANE_ID")
				if pane == "" {
					return errors.New("give a PR, or --pane ID (or run it inside a herdr pane)")
				}
			}
			removed, err := untrack(e, key, pane)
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

func untrack(e *env, key, pane string) ([]string, error) {
	var removed []string
	err := e.store.Update(func(st *state.State) error {
		for k, entry := range st.PRs {
			if (key != "" && k == key) || (key == "" && entry.PaneID == pane) {
				delete(st.PRs, k)
				removed = append(removed, k)
			}
		}
		return nil
	})
	sort.Strings(removed)
	return removed, err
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
	if len(res.Placed) > 0 {
		fmt.Fprintln(w)
	}
	for _, pl := range res.Placed {
		prefix := "→"
		if res.DryRun {
			prefix = "would"
		}
		line := fmt.Sprintf("%s %s", prefix, pl.Describe())
		if pl.Error != "" {
			line += "  [failed: " + pl.Error + "]"
		}
		fmt.Fprintln(w, line)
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
					return p.Cycle(ctx, false)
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
			removed, err := untrack(e, "", pane)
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
