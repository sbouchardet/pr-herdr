// Package config loads config.toml and resolves directories and the GitHub token.
package config

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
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

// DefaultRules apply only when config.toml defines no [[rules]].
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

// Matches reports whether the rule applies to an event kind ("*", exact, or "prefix.*").
func (r Rule) Matches(kind string) bool {
	for _, p := range r.On {
		if p == "*" || p == kind {
			return true
		}
		if strings.HasSuffix(p, ".*") && strings.HasPrefix(kind, strings.TrimSuffix(p, "*")) {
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

// Config is the effective configuration.
type Config struct {
	Interval  time.Duration
	Discover  bool
	Queries   []string
	Notifiers []string
	Rules     []Rule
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
	Rules []Rule `toml:"rules"`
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
	if fc.Rules != nil {
		cfg.Rules = fc.Rules
	}
	for i, r := range cfg.Rules {
		if r.Action == "" {
			cfg.Rules[i].Action = ActionNotify
		}
		if len(r.On) == 0 {
			cfg.Rules[i].On = []string{"*"}
		}
		if !slices.Contains([]string{ActionNotify, ActionPrompt, ActionRun}, cfg.Rules[i].Action) {
			return nil, fmt.Errorf("rule %d: unknown action %q (notify, prompt or run)", i+1, r.Action)
		}
		if r.Action == ActionRun && r.Template == "" {
			return nil, fmt.Errorf("rule %d: action \"run\" needs a template (the command)", i+1)
		}
	}
	return cfg, nil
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

// ConfigDir is herdr's plugin config dir. Plugin commands get it via env; pane
// shells (where `pr-herdr track` runs) don't, so ask the herdr CLI, then fall back to XDG.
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
	return filepath.Join(xdg("XDG_CONFIG_HOME", ".config"), PluginID)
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
