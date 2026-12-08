package cli

import (
	"cmp"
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

			if cfg != nil {
				detail, err := defaultsCheck(cfg)
				check("defaults", err, detail)
				for _, p := range cfg.Repos {
					check("repo", repoCheck(p), repoDetail(ctx, e.herdr, cfg, p))
				}
			}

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
	return fmt.Sprintf("%s, %d rule(s), %d repo(s), poll every %s", src, len(cfg.AllRules()), len(cfg.Repos), cfg.Interval)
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
	for _, r := range cfg.AllRules() {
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

// repoCheck fails only on what config can fix: a cwd that isn't a directory.
// A session that isn't running is reported by repoDetail, not failed.
func repoCheck(p config.Repo) error {
	if p.Cwd == "" {
		return nil
	}
	if fi, err := os.Stat(p.Cwd); err != nil || !fi.IsDir() {
		return fmt.Errorf("%s: cwd %s is not a directory", p.Repo, p.Cwd)
	}
	return nil
}

// defaultsCheck fails when no PR can get a tab from discover: no workspace in
// [defaults] nor in any [[repos]] entry.
func defaultsCheck(cfg *config.Config) (string, error) {
	d := cfg.Defaults
	if d.Workspace != "" {
		d.Session = cmp.Or(d.Session, config.DefaultSession)
		parts := []string{fmt.Sprintf("session %q, workspace %q", d.Session, d.Workspace)}
		return strings.Join(append(parts, agentParts(d)...), ", "), nil
	}
	for _, p := range cfg.Repos {
		if p.Workspace != "" {
			return "no workspace: PRs of other repos can't be tracked from discover", nil
		}
	}
	return "", errors.New("no workspace in [defaults] nor in any [[repos]]: discover can't open a tab for any PR")
}

func agentParts(d config.Destination) []string {
	if d.Agent == "" {
		return []string{"no agent"}
	}
	prompt := "no start_prompt"
	if d.StartPrompt != "" {
		prompt = "start_prompt"
	}
	return []string{"agent " + d.Agent, prompt}
}

func repoDetail(ctx context.Context, h herdr.Client, cfg *config.Config, p config.Repo) string {
	d := cfg.DestinationFor(p.Repo)
	if d.Workspace == "" {
		return p.Repo + ": no workspace here nor in [defaults]; discover can't track its PRs"
	}
	s := fmt.Sprintf("%s → workspace %q in session %q", p.Repo, d.Workspace, d.Session)
	if h.In(d.Session).Ping(ctx) != nil {
		s += " (not running; discover can't open tabs there)"
	}
	if d.Agent == "" {
		return s
	}
	s += ", agent " + d.Agent
	if d.StartPrompt != "" {
		s += ", start_prompt"
	}
	return s
}
