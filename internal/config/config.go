// Package config loads config.toml and resolves directories and the GitHub token.
package config

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
)

// PluginID is the herdr plugin id, also used for directory names.
const PluginID = "pr-herdr"

// Rule actions.
const (
	ActionNotify = "notify" // send through notifiers (any PR)
	ActionPrompt = "prompt" // herdr agent prompt to the linked pane
	ActionRun    = "run"    // herdr pane run in the linked pane
)

// DefaultQueries are the GitHub searches used to discover "my" PRs.
var DefaultQueries = []string{
	"is:pr is:open author:@me",
	"is:pr is:open review-requested:@me",
}

// DefaultNotifiers is used when [notify] notifiers is not set.
var DefaultNotifiers = []string{"herdr"}

// DefaultRules apply only when config.toml defines no rules at all (neither
// [[rules]] nor [[repos.rules]]).
var DefaultRules = []Rule{
	{On: []string{"*"}, Action: ActionNotify},
	{
		On:       []string{"review.changes_requested"},
		Action:   ActionPrompt,
		Template: "{actor} requested changes on PR {repo}#{number} ({url}). Read the review and address it.",
	},
	{
		On:       []string{"ci.failed"},
		Action:   ActionPrompt,
		Template: "CI failed on PR {repo}#{number} ({url}). Investigate and fix it.",
	},
}

// Rule maps event kinds to an action.
type Rule struct {
	On         StringList `toml:"on"`
	Action     string     `toml:"action"`
	Template   string     `toml:"template"`
	OnlyLinked bool       `toml:"only_linked"` // skip PRs without a pane
	Notifiers  []string   `toml:"notifiers"`   // overrides [notify] notifiers for this rule
}

// ExplicitKinds are event kinds that no wildcard matches: a rule must name them.
// pr.discovered can fire for many PRs at once (a search or repo added to the
// config), so it never reaches a rule by accident.
var ExplicitKinds = map[string]bool{"pr.discovered": true}

// Matches reports whether the rule applies to an event kind ("*", exact, or
// "prefix.*"; wildcards skip ExplicitKinds).
func (r Rule) Matches(kind string) bool {
	for _, p := range r.On {
		if p == kind {
			return true
		}
		if ExplicitKinds[kind] {
			continue
		}
		if p == "*" || strings.HasSuffix(p, ".*") && strings.HasPrefix(kind, strings.TrimSuffix(p, "*")) {
			return true
		}
	}
	return false
}

// StringList accepts either a TOML string or an array of strings.
type StringList []string

// UnmarshalTOML implements toml.Unmarshaler.
func (s *StringList) UnmarshalTOML(v any) error {
	switch v := v.(type) {
	case string:
		*s = []string{v}
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			str, ok := item.(string)
			if !ok {
				return fmt.Errorf("expected strings, got %T", item)
			}
			out = append(out, str)
		}
		*s = out
	default:
		return fmt.Errorf("expected string or array of strings, got %T", v)
	}
	return nil
}

// Repo configures the PRs of one repo, or of every repo a glob matches: where
// their panes go and which extra rules apply to them.
type Repo struct {
	Repo      string `toml:"repo"`      // "owner/repo" or a glob such as "owner/*"
	Session   string `toml:"session"`   // herdr session; "" = DefaultSession (see HerdrSession)
	Workspace string `toml:"workspace"` // workspace label; "" = no automatic pane
	Cwd       string `toml:"cwd"`       // directory the PR's tab opens in
	Agent     string `toml:"agent"`     // agent kind started in the PR's pane (herdr agent start --kind)
	// StartPrompt is sent to the agent once, when tracking the PR opens its tab.
	StartPrompt string `toml:"start_prompt"`
	Rules       []Rule `toml:"rules"` // added to the global rules for this repo's PRs
}

// Destination is where a newly tracked PR's tab opens and what starts in it.
type Destination struct {
	Session     string
	Workspace   string
	Cwd         string
	Agent       string
	StartPrompt string
	Source      string // "defaults" or the matching [[repos]] pattern
}

func (d Destination) with(r Repo) Destination {
	return Destination{
		Session:     cmp.Or(r.Session, d.Session),
		Workspace:   cmp.Or(r.Workspace, d.Workspace),
		Cwd:         cmp.Or(r.Cwd, d.Cwd),
		Agent:       cmp.Or(r.Agent, d.Agent),
		StartPrompt: cmp.Or(r.StartPrompt, d.StartPrompt),
		Source:      r.Repo,
	}
}

func (d Destination) validate(where string) error {
	if d.Agent != "" && d.Workspace == "" {
		return fmt.Errorf("%s: agent needs workspace (the agent runs in the PR's pane)", where)
	}
	if d.StartPrompt != "" && d.Agent == "" {
		return fmt.Errorf("%s: start_prompt needs agent (the prompt goes to the agent started in the PR's tab)", where)
	}
	return nil
}

// DefaultSession is the herdr session used when a [[repos]] entry sets none.
const DefaultSession = "default"

// HerdrSession is the herdr session the repo's tabs go to: Session, or DefaultSession.
func (p Repo) HerdrSession() string {
	if p.Session == "" {
		return DefaultSession
	}
	return p.Session
}

// Matches reports whether the entry covers a repo ("owner/repo", case-insensitive).
func (p Repo) Matches(repo string) bool {
	ok, _ := path.Match(strings.ToLower(p.Repo), strings.ToLower(repo))
	return ok
}

// Config is the effective configuration.
type Config struct {
	Interval  time.Duration
	Discover  bool
	Queries   []string
	Notifiers []string
	Rules     []Rule // global: apply to every PR
	Repos     []Repo
	Defaults  Destination // [defaults]; Source is "defaults"
	GitHubAPI string

	Token       string
	TokenSource string // "GITHUB_TOKEN", ".env", "gh auth token" or ""
	Path        string // config.toml path (may not exist)
}

type fileConfig struct {
	Poll struct {
		IntervalSeconds *int `toml:"interval_seconds"`
	} `toml:"poll"`
	Discover struct {
		Enabled *bool    `toml:"enabled"`
		Queries []string `toml:"queries"`
	} `toml:"discover"`
	Notify struct {
		Notifiers []string `toml:"notifiers"`
	} `toml:"notify"`
	GitHub struct {
		API string `toml:"api"`
	} `toml:"github"`
	Defaults struct {
		Session     string `toml:"session"`
		Workspace   string `toml:"workspace"`
		Cwd         string `toml:"cwd"`
		Agent       string `toml:"agent"`
		StartPrompt string `toml:"start_prompt"`
	} `toml:"defaults"`
	Rules []Rule `toml:"rules"`
	Repos []Repo `toml:"repos"`
}

// RepoFor returns the first [[repos]] entry matching repo, or nil.
func (c *Config) RepoFor(repo string) *Repo {
	for i := range c.Repos {
		if c.Repos[i].Matches(repo) {
			return &c.Repos[i]
		}
	}
	return nil
}

// DestinationFor resolves where a PR of repo is tracked: [defaults], with
// every field the first matching [[repos]] entry sets taking precedence.
func (c *Config) DestinationFor(repo string) Destination {
	d := c.Defaults
	if r := c.RepoFor(repo); r != nil {
		d = d.with(*r)
	}
	if d.Session == "" {
		d.Session = DefaultSession
	}
	return d
}

// Follows reports whether PRs of repo are followed: every repo when [[repos]]
// is empty, otherwise only the repos it lists.
func (c *Config) Follows(repo string) bool {
	return len(c.Repos) == 0 || c.RepoFor(repo) != nil
}

// AllRules returns the global rules and every [[repos]] entry's rules.
func (c *Config) AllRules() []Rule {
	out := append([]Rule{}, c.Rules...)
	for _, p := range c.Repos {
		out = append(out, p.Rules...)
	}
	return out
}

// RulesFor returns the global rules plus those of the repo's [[repos]] entry.
func (c *Config) RulesFor(repo string) []Rule {
	p := c.RepoFor(repo)
	if p == nil || len(p.Rules) == 0 {
		return c.Rules
	}
	return append(append([]Rule{}, c.Rules...), p.Rules...)
}

// Parse parses config.toml content (strict: unknown keys are errors).
func Parse(data string) (*Config, error) {
	var fc fileConfig
	md, err := toml.Decode(data, &fc)
	if err != nil {
		return nil, err
	}
	if undecoded := md.Undecoded(); len(undecoded) > 0 {
		keys := make([]string, len(undecoded))
		for i, k := range undecoded {
			keys[i] = k.String()
		}
		return nil, fmt.Errorf("unknown config keys: %s", strings.Join(keys, ", "))
	}
	cfg := &Config{
		Interval:  120 * time.Second,
		Discover:  true,
		Queries:   DefaultQueries,
		Notifiers: DefaultNotifiers,
		Rules:     DefaultRules,
		GitHubAPI: fc.GitHub.API,
	}
	if p := fc.Poll.IntervalSeconds; p != nil {
		cfg.Interval = time.Duration(max(30, *p)) * time.Second
	}
	if e := fc.Discover.Enabled; e != nil {
		cfg.Discover = *e
	}
	if fc.Discover.Queries != nil {
		cfg.Queries = fc.Discover.Queries
	}
	if fc.Notify.Notifiers != nil {
		cfg.Notifiers = fc.Notify.Notifiers
	}
	fd := fc.Defaults
	cfg.Defaults = Destination{
		Session: fd.Session, Workspace: fd.Workspace, Cwd: expandHome(fd.Cwd),
		Agent: fd.Agent, StartPrompt: fd.StartPrompt, Source: "defaults",
	}
	if err := cfg.Defaults.validate("[defaults]"); err != nil {
		return nil, err
	}
	anyRepoRules := false
	for i := range fc.Repos {
		p := &fc.Repos[i]
		where := fmt.Sprintf("repo %d", i+1)
		if p.Repo == "" {
			return nil, fmt.Errorf("%s: repo is required", where)
		}
		where = fmt.Sprintf("repo %q", p.Repo)
		if _, err := path.Match(p.Repo, ""); err != nil {
			return nil, fmt.Errorf("%s: bad repo pattern: %w", where, err)
		}
		p.Cwd = expandHome(p.Cwd)
		if err := cfg.Defaults.with(*p).validate(where); err != nil {
			return nil, err
		}
		if err := normalizeRules(p.Rules, where+" rule"); err != nil {
			return nil, err
		}
		anyRepoRules = anyRepoRules || len(p.Rules) > 0
	}
	cfg.Repos = fc.Repos
	if fc.Rules != nil || anyRepoRules {
		cfg.Rules = fc.Rules
	}
	if err := normalizeRules(cfg.Rules, "rule"); err != nil {
		return nil, err
	}
	return cfg, nil
}

func normalizeRules(rules []Rule, what string) error {
	for i, r := range rules {
		if r.Action == "" {
			rules[i].Action = ActionNotify
		}
		if len(r.On) == 0 {
			rules[i].On = []string{"*"}
		}
		if !slices.Contains([]string{ActionNotify, ActionPrompt, ActionRun}, rules[i].Action) {
			return fmt.Errorf("%s %d: unknown action %q (notify, prompt or run)", what, i+1, r.Action)
		}
		if r.Action == ActionRun && r.Template == "" {
			return fmt.Errorf("%s %d: action \"run\" needs a template (the command)", what, i+1)
		}
	}
	return nil
}

func expandHome(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		home, _ := os.UserHomeDir()
		return filepath.Join(home, p[1:])
	}
	return p
}

// Load reads config.toml from the config dir and resolves the GitHub token.
func Load(ctx context.Context) (*Config, error) {
	dir := ConfigDir(ctx)
	path := filepath.Join(dir, "config.toml")
	raw, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	cfg, err := Parse(string(raw))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	cfg.Path = path
	cfg.Token, cfg.TokenSource = resolveToken(ctx, dir)
	return cfg, nil
}

// resolveToken: GITHUB_TOKEN env, then .env in the config dir, then `gh auth token`
// (the normal source; read fresh each time so tokens refreshed by gh are picked up).
func resolveToken(ctx context.Context, dir string) (token, source string) {
	if t := os.Getenv("GITHUB_TOKEN"); t != "" {
		return t, "GITHUB_TOKEN"
	}
	env := readEnvFile(filepath.Join(dir, ".env"))
	for _, k := range []string{"GITHUB_TOKEN", "GH_TOKEN"} {
		if t := env[k]; t != "" {
			return t, ".env"
		}
	}
	if t := GhTokenFunc(ctx); t != "" {
		return t, "gh auth token"
	}
	return "", ""
}

// GhTokenFunc runs `gh auth token`; swappable in tests.
var GhTokenFunc = func(ctx context.Context) string {
	gh, err := exec.LookPath("gh")
	if err != nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, gh, "auth", "token").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func readEnvFile(path string) map[string]string {
	values := map[string]string{}
	f, err := os.Open(path)
	if err != nil {
		return values
	}
	defer func() { _ = f.Close() }()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(k), "export "))
		values[k] = strings.Trim(strings.TrimSpace(v), `'"`)
	}
	return values
}

// ConfigDir is herdr's plugin config dir: what `herdr plugin config-dir pr-herdr`
// answers. Plugin commands get it via env; pane shells (where `pr-herdr track`
// runs) don't, so ask the herdr CLI. If herdr can't answer, build the same path
// with herdr's rule: $XDG_CONFIG_HOME/herdr/plugins/config/<id>.
func ConfigDir(ctx context.Context) string {
	if d := os.Getenv("HERDR_PLUGIN_CONFIG_DIR"); d != "" {
		return d
	}
	if bin := HerdrBin(); bin != "" {
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		out, err := exec.CommandContext(ctx, bin, "plugin", "config-dir", PluginID).Output()
		if d := strings.TrimSpace(string(out)); err == nil && d != "" {
			return d
		}
	}
	return filepath.Join(xdg("XDG_CONFIG_HOME", ".config"), "herdr", "plugins", "config", PluginID)
}

// StateDir deliberately ignores HERDR_PLUGIN_STATE_DIR: the daemon (started by
// herdr, has the env var) and `pr-herdr track` in a pane shell (doesn't) must
// share one state.json. PR_HERDR_STATE_DIR overrides (tests, smoke runs).
func StateDir() string {
	if d := os.Getenv("PR_HERDR_STATE_DIR"); d != "" {
		return d
	}
	return filepath.Join(xdg("XDG_STATE_HOME", filepath.Join(".local", "state")), PluginID)
}

// HerdrBin is the herdr executable: HERDR_BIN_PATH (set by herdr for plugin commands), else PATH.
func HerdrBin() string {
	if b := os.Getenv("HERDR_BIN_PATH"); b != "" {
		return b
	}
	b, _ := exec.LookPath("herdr")
	return b
}

func xdg(env, fallback string) string {
	if d := os.Getenv(env); d != "" {
		return d
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, fallback)
}
