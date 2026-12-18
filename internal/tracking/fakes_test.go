package tracking

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/sbouchardet/pr-herdr/internal/config"
	"github.com/sbouchardet/pr-herdr/internal/diff"
	"github.com/sbouchardet/pr-herdr/internal/github"
	"github.com/sbouchardet/pr-herdr/internal/state"
)

type fakeGH struct {
	mu        sync.Mutex
	prs       map[string]*github.Snapshot
	searches  map[string][]string
	failQuery map[string]bool
	failFetch map[string]bool
}

func (f *fakeGH) SearchPRs(_ context.Context, q string) ([]string, error) {
	if f.failQuery[q] {
		return nil, fmt.Errorf("search %q: boom", q)
	}
	return f.searches[q], nil
}

func (f *fakeGH) FetchPR(_ context.Context, key string) (*github.Snapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failFetch[key] {
		return nil, errors.New("GitHub HTTP 502: bad gateway")
	}
	for k, pr := range f.prs {
		if strings.EqualFold(k, key) {
			return pr, nil
		}
	}
	return nil, nil
}

type fakeStore struct {
	st         *state.State
	failUpdate bool
}

func newStore() *fakeStore {
	return &fakeStore{st: &state.State{Version: 1, PRs: map[string]*state.Entry{}}}
}

func (s *fakeStore) Read() (*state.State, error) { return clone(s.st), nil }

func (s *fakeStore) Update(fn func(*state.State) error) error {
	if s.failUpdate {
		return errors.New("state.json: unexpected end of JSON input")
	}
	next := clone(s.st)
	if err := fn(next); err != nil {
		return err
	}
	s.st = next
	return nil
}

func clone(st *state.State) *state.State {
	raw, _ := json.Marshal(st)
	out := &state.State{}
	_ = json.Unmarshal(raw, out)
	if out.PRs == nil {
		out.PRs = map[string]*state.Entry{}
	}
	return out
}

type fakePanes struct {
	calls        []string
	tabs         int
	failOpen     bool
	failTitle    bool
	onOpen       func()
	infos        map[string]PaneInfo
	failDescribe bool
	failAgent    bool
	failPrompt   bool
}

func (p *fakePanes) DescribePane(_ context.Context, _, pane string) (PaneInfo, error) {
	if p.failDescribe {
		return p.infos[pane], errors.New("herdr workspace list: timeout")
	}
	return p.infos[pane], nil
}

// formatTokens records tokens as "name=value" sorted by name; "name=" clears one.
func formatTokens(tokens map[string]string) string {
	parts := make([]string, 0, len(tokens))
	for _, name := range slices.Sorted(maps.Keys(tokens)) {
		parts = append(parts, name+"="+tokens[name])
	}
	return strings.Join(parts, " ")
}

// tokensOf is how fakePanes records the tokens of pr's pane.
func tokensOf(pr *github.Snapshot) string { return " | " + formatTokens(diff.PaneTokens(*pr)) }

// clearedTokens is how fakePanes records the tokens of an untracked pane.
const clearedTokens = " | pr= pr_status="

func (p *fakePanes) record(parts ...string) { p.calls = append(p.calls, strings.Join(parts, " | ")) }

func (p *fakePanes) OpenTab(_ context.Context, session, workspace, label, cwd string) (string, error) {
	p.record("open", session, workspace, label, cwd)
	if p.failOpen {
		return "", errors.New("herdr down")
	}
	if p.onOpen != nil {
		p.onOpen()
	}
	p.tabs++
	return fmt.Sprintf("w%d:p1", p.tabs), nil
}

func (p *fakePanes) ReportMetadata(_ context.Context, session, pane, title string, tokens map[string]string) error {
	p.record("title", session, pane, title, formatTokens(tokens))
	if p.failTitle {
		return errors.New("pane gone")
	}
	return nil
}

func (p *fakePanes) StartAgent(_ context.Context, session, pane, name, kind string) error {
	p.record("agent", session, pane, name, kind)
	if p.failAgent {
		return errors.New("agent_start_timeout")
	}
	return nil
}

func (p *fakePanes) PromptAgent(_ context.Context, session, pane, text string) error {
	p.record("prompt", session, pane, text)
	if p.failPrompt {
		return errors.New("agent_blocked")
	}
	return nil
}

func (p *fakePanes) kinds() []string {
	var out []string
	for _, c := range p.calls {
		kind, _, _ := strings.Cut(c, " | ")
		out = append(out, kind)
	}
	return out
}

func openPR(repo string, number int) *github.Snapshot {
	return &github.Snapshot{
		Repo: repo, Number: number, Title: "Add thing", Author: "marina", State: "OPEN",
		URL: fmt.Sprintf("https://github.com/%s/pull/%d", repo, number),
	}
}

func mustConfig(t *testing.T, data string) *config.Config {
	t.Helper()
	cfg, err := config.Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func quietLog() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }
