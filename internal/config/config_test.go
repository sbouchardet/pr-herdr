package config

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestDefaults(t *testing.T) {
	cfg, err := Parse("")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Interval != 120*time.Second || !cfg.Discover || len(cfg.Rules) != len(DefaultRules) {
		t.Fatalf("unexpected defaults %+v", cfg)
	}
	if !slices.Equal(cfg.Notifiers, []string{"herdr"}) {
		t.Fatalf("notifiers %v", cfg.Notifiers)
	}
}

func TestIntervalFloor(t *testing.T) {
	cfg, err := Parse("[poll]\ninterval_seconds = 1\n")
	if err != nil || cfg.Interval != 30*time.Second {
		t.Fatalf("got %v, %v", cfg, err)
	}
}

func TestRules(t *testing.T) {
	cfg, err := Parse(`
[notify]
notifiers = ["herdr"]

[[rules]]
on = "ci.failed"
action = "prompt"

[[rules]]
on = ["review.*"]
notifiers = ["other"]
`)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(cfg.Rules[0].On, []string{"ci.failed"}) {
		t.Errorf("string `on` not accepted: %v", cfg.Rules[0].On)
	}
	r := cfg.Rules[1]
	if r.Action != ActionNotify || !r.Matches("review.approved") || r.Matches("ci.failed") {
		t.Errorf("rule 2 wrong: %+v", r)
	}
	if !slices.Equal(r.Notifiers, []string{"other"}) {
		t.Errorf("rule notifiers %v", r.Notifiers)
	}
}

func TestWildcardsSkipExplicitKinds(t *testing.T) {
	for _, on := range []string{"*", "pr.*"} {
		r := Rule{On: []string{on}}
		if r.Matches("pr.discovered") || !r.Matches("pr.merged") {
			t.Errorf("%q: pr.discovered must need its own name", on)
		}
	}
	if !(Rule{On: []string{"*", "pr.discovered"}}).Matches("pr.discovered") {
		t.Error("named pr.discovered not matched")
	}
}

func TestInvalid(t *testing.T) {
	for name, data := range map[string]string{
		"bad action":       "[[rules]]\naction = \"explode\"\n",
		"run without cmd":  "[[rules]]\naction = \"run\"\n",
		"unknown key":      "[poll]\nintervall = 3\n",
		"bad `on` element": "[[rules]]\non = [1]\n",
	} {
		if _, err := Parse(data); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
}

func TestExampleConfigParses(t *testing.T) {
	raw, err := os.ReadFile("../../config.example.toml")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Parse(string(raw)); err != nil {
		t.Fatal(err)
	}
}

func TestTokenOrder(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HERDR_PLUGIN_CONFIG_DIR", dir)
	t.Setenv("GITHUB_TOKEN", "")
	orig := GhTokenFunc
	t.Cleanup(func() { GhTokenFunc = orig })
	GhTokenFunc = func(context.Context) string { return "from-gh" }
	ctx := context.Background()

	check := func(wantToken, wantSource string) {
		t.Helper()
		cfg, err := Load(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if cfg.Token != wantToken || cfg.TokenSource != wantSource {
			t.Fatalf("got %q from %q, want %q from %q", cfg.Token, cfg.TokenSource, wantToken, wantSource)
		}
	}
	check("from-gh", "gh auth token")
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("export GITHUB_TOKEN='from-file'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	check("from-file", ".env")
	t.Setenv("GITHUB_TOKEN", "from-env")
	check("from-env", "GITHUB_TOKEN")
}

func TestLoadReportsPath(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HERDR_PLUGIN_CONFIG_DIR", dir)
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte("[[rules]]\naction = \"nope\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Load(context.Background())
	if err == nil || !strings.Contains(err.Error(), "config.toml") {
		t.Fatalf("error should name the file: %v", err)
	}
}

func TestRepos(t *testing.T) {
	home, _ := os.UserHomeDir()
	cfg, err := Parse(`
[[repos]]
repo = "acme/*"
session = "default"
workspace = "acme"
cwd = "~/src"

  [[repos.rules]]
  on = "ci.failed"
  action = "prompt"
`)
	if err != nil {
		t.Fatal(err)
	}
	p := cfg.RepoFor("ACME/App")
	if p == nil || p.HerdrSession() != "default" || p.Cwd != filepath.Join(home, "src") {
		t.Fatalf("repo %+v", p)
	}
	if cfg.Follows("other/x") || !cfg.Follows("acme/x") {
		t.Error("Follows wrong")
	}
	// Repo rules exist, so the built-in default rules don't apply.
	if len(cfg.Rules) != 0 || len(cfg.RulesFor("acme/x")) != 1 || len(cfg.RulesFor("other/x")) != 0 {
		t.Errorf("rules: global %d, acme %d", len(cfg.Rules), len(cfg.RulesFor("acme/x")))
	}
	if noRepos, _ := Parse(""); !noRepos.Follows("any/repo") {
		t.Error("without repos every repo is followed")
	}
}

func TestInvalidRepos(t *testing.T) {
	for name, data := range map[string]string{
		"no repo":            "[[repos]]\nworkspace = \"w\"\n",
		"agent no workspace": "[[repos]]\nrepo = \"a/b\"\nagent = \"claude\"\n",
		"bad repo rule":      "[[repos]]\nrepo = \"a/b\"\n[[repos.rules]]\naction = \"run\"\n",
		"bad pattern":        "[[repos]]\nrepo = \"a/[\"\n",
		"unknown key":        "[[repos]]\nrepo = \"a/b\"\ncheckout = \"x\"\n",
	} {
		if _, err := Parse(data); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
}

// Without herdr to ask, ConfigDir builds the path herdr would answer.
func TestConfigDirWithoutHerdr(t *testing.T) {
	cfgHome := t.TempDir()
	t.Setenv("HERDR_PLUGIN_CONFIG_DIR", "")
	t.Setenv("HERDR_BIN_PATH", "")
	t.Setenv("PATH", "")
	t.Setenv("XDG_CONFIG_HOME", cfgHome)
	want := filepath.Join(cfgHome, "herdr", "plugins", "config", "pr-herdr")
	if got := ConfigDir(context.Background()); got != want {
		t.Fatalf("got %s, want %s", got, want)
	}
}

func TestRepoWithoutSessionUsesDefault(t *testing.T) {
	cfg, err := Parse("[[repos]]\nrepo = \"a/b\"\nworkspace = \"w\"\n")
	if err != nil {
		t.Fatal(err)
	}
	if r := cfg.Repos[0]; r.Session != "" || r.HerdrSession() != DefaultSession {
		t.Fatalf("session %q, herdr session %q", r.Session, r.HerdrSession())
	}
}

func TestDestinationForMergesRepoOverDefaults(t *testing.T) {
	cfg, err := Parse(`
[defaults]
workspace = "PRs"
agent = "claude"

[[repos]]
repo = "acme/app"
workspace = "app PRs"
start_prompt = "Review {url}"
`)
	if err != nil {
		t.Fatal(err)
	}
	want := Destination{Session: "default", Workspace: "app PRs", Agent: "claude", StartPrompt: "Review {url}", Source: "acme/app"}
	if got := cfg.DestinationFor("acme/app"); got != want {
		t.Errorf("acme/app: got %+v, want %+v", got, want)
	}
	want = Destination{Session: "default", Workspace: "PRs", Agent: "claude", Source: "defaults"}
	if got := cfg.DestinationFor("other/x"); got != want {
		t.Errorf("other/x: got %+v, want %+v", got, want)
	}
}

func TestStartPromptNeedsAgent(t *testing.T) {
	for name, data := range map[string]string{
		"defaults": "[defaults]\nworkspace = \"PRs\"\nstart_prompt = \"x\"\n",
		"repo":     "[defaults]\nworkspace = \"PRs\"\n[[repos]]\nrepo = \"a/b\"\nstart_prompt = \"x\"\n",
	} {
		_, err := Parse(data)
		if err == nil || !strings.Contains(err.Error(), "start_prompt needs agent") {
			t.Errorf("%s: got %v", name, err)
		}
	}
	if _, err := Parse("[defaults]\nworkspace = \"PRs\"\nagent = \"claude\"\n[[repos]]\nrepo = \"a/b\"\nstart_prompt = \"x\"\n"); err != nil {
		t.Errorf("agent from defaults: %v", err)
	}
}

func TestAgentNeedsWorkspaceAfterDefaults(t *testing.T) {
	if _, err := Parse("[defaults]\nworkspace = \"PRs\"\n[[repos]]\nrepo = \"a/b\"\nagent = \"claude\"\n"); err != nil {
		t.Errorf("workspace from defaults: %v", err)
	}
	if _, err := Parse("[defaults]\nagent = \"claude\"\n"); err == nil || !strings.Contains(err.Error(), "agent needs workspace") {
		t.Errorf("defaults agent without workspace: %v", err)
	}
}
