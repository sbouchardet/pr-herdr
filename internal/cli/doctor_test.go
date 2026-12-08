package cli

import (
	"context"
	"strings"
	"testing"

	"github.com/sbouchardet/pr-herdr/internal/config"
	"github.com/sbouchardet/pr-herdr/internal/herdr/herdrtest"
)

func parse(t *testing.T, data string) *config.Config {
	t.Helper()
	cfg, err := config.Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestDefaultsCheckFailsWithoutAnyWorkspace(t *testing.T) {
	if _, err := defaultsCheck(parse(t, "")); err == nil || !strings.Contains(err.Error(), "no workspace in [defaults] nor in any [[repos]]") {
		t.Fatalf("got %v", err)
	}
}

func TestDefaultsCheckWarnsWhenOnlyReposHaveAWorkspace(t *testing.T) {
	detail, err := defaultsCheck(parse(t, "[[repos]]\nrepo = \"a/b\"\nworkspace = \"w\"\n"))
	if err != nil || !strings.Contains(detail, "PRs of other repos can't be tracked from discover") {
		t.Fatalf("got %q, %v", detail, err)
	}
}

func TestDefaultsCheckShowsDefaults(t *testing.T) {
	detail, err := defaultsCheck(parse(t, "[defaults]\nworkspace = \"PRs\"\nagent = \"claude\"\n"))
	if err != nil || detail != `session "default", workspace "PRs", agent claude, no start_prompt` {
		t.Fatalf("got %q, %v", detail, err)
	}
}

func TestRepoDetailShowsMergedDestination(t *testing.T) {
	cfg := parse(t, "[defaults]\nworkspace = \"PRs\"\nagent = \"claude\"\n[[repos]]\nrepo = \"acme/app\"\nsession = \"work\"\n")
	h := &herdrtest.Fake{DeadSessions: map[string]bool{"work": true}}
	got := repoDetail(context.Background(), h, cfg, cfg.Repos[0])
	want := `acme/app → workspace "PRs" in session "work" (not running; discover can't open tabs there), agent claude`
	if got != want {
		t.Fatalf("got  %q\nwant %q", got, want)
	}
}
