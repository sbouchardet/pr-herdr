package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/sbouchardet/pr-herdr/internal/config"
	"github.com/sbouchardet/pr-herdr/internal/daemon"
	"github.com/sbouchardet/pr-herdr/internal/github"
	"github.com/sbouchardet/pr-herdr/internal/herdr"
	"github.com/sbouchardet/pr-herdr/internal/notify"
)

func doctorCmd(e *env) *cobra.Command {
	return &cobra.Command{
		Use:   "doctor",
		Short: "Check GitHub auth, herdr, the daemon and the config",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			failed := 0
			check := func(name string, err error, okDetail string) {
				if err != nil {
					failed++
					fmt.Fprintf(e.stdout, "✗ %-10s %v\n", name, err)
					return
				}
				fmt.Fprintf(e.stdout, "✓ %-10s %s\n", name, okDetail)
			}

			cfg, err := config.Load(ctx)
			check("config", err, configDetail(cfg))
			if cfg != nil {
				_, err := notify.Build(allNotifiers(cfg), notify.Deps{Herdr: e.herdr})
				check("notifiers", err, strings.Join(allNotifiers(cfg), ", ")+" (available: "+strings.Join(notify.Available(), ", ")+")")
				login, err := githubLogin(ctx, cfg)
				check("github", err, fmt.Sprintf("authenticated as %s (token from %s)", login, cfg.TokenSource))
			}

			bin := config.HerdrBin()
			var binErr error
			if bin == "" {
				binErr = errors.New("herdr executable not found (HERDR_BIN_PATH or PATH)")
			}
			check("herdr bin", binErr, bin)
			check("herdr", e.herdr.Ping(ctx), "answering on "+herdr.SocketPath())

			st, err := daemon.Client{Paths: e.paths}.Status(ctx)
			detail := ""
			if st != nil {
				detail = fmt.Sprintf("running (pid %d), log: %s", st.PID, st.LogPath)
			}
			check("daemon", err, detail)

			fmt.Fprintln(e.stdout, "\nconfig dir:", config.ConfigDir(ctx))
			fmt.Fprintln(e.stdout, "state dir: ", config.StateDir())
			if failed > 0 {
				return &ExitError{Code: 1}
			}
			return nil
		},
	}
}

func configDetail(cfg *config.Config) string {
	if cfg == nil {
		return ""
	}
	src := "defaults (no config.toml)"
	if _, err := os.Stat(cfg.Path); err == nil {
		src = cfg.Path
	}
	return fmt.Sprintf("%s, %d rule(s), poll every %s", src, len(cfg.Rules), cfg.Interval)
}

func allNotifiers(cfg *config.Config) []string {
	seen := map[string]bool{}
	var out []string
	add := func(names []string) {
		for _, n := range names {
			if !seen[n] {
				seen[n] = true
				out = append(out, n)
			}
		}
	}
	add(cfg.Notifiers)
	for _, r := range cfg.Rules {
		add(r.Notifiers)
	}
	return out
}

func githubLogin(ctx context.Context, cfg *config.Config) (string, error) {
	gh, err := github.New(cfg.Token, cfg.GitHubAPI)
	if err != nil {
		return "", err
	}
	return gh.Viewer(ctx)
}
