// Package herdrtest provides a recording fake of herdr.Client for tests.
package herdrtest

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/sbouchardet/pr-herdr/internal/herdr"
)

// Fake records calls. Set Dead to make Ping fail, Panes to restrict PaneExists,
// FailPrompt to make PromptAgent fail, DeadSessions to make Ping fail in a session.
//
// Calls made through In(session) are recorded with an "@session" suffix on
// their first field, e.g. "open@work | app PRs | acme/app#7 | /src".
type Fake struct {
	mu           sync.Mutex
	Calls        []string
	Dead         bool
	DeadSessions map[string]bool
	Panes        map[string]bool // nil = every pane exists
	FailPrompt   bool
	FailOpen     bool
	PaneInfos    map[string]herdr.PaneInfo // pane id → what DescribePane answers
	tabs         int
}

// session is the Fake as seen through In.
type session struct {
	*Fake
	name string
}

func (f *Fake) record(sess string, parts ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if sess != "" {
		parts[0] += "@" + sess
	}
	f.Calls = append(f.Calls, strings.Join(parts, " | "))
}

// Recorded returns a copy of the calls so far.
func (f *Fake) Recorded() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.Calls...)
}

// In implements herdr.Client.
func (f *Fake) In(name string) herdr.Client {
	if name == "" {
		return f
	}
	return session{f, name}
}

// In implements herdr.Client (a session's session is the named one).
func (s session) In(name string) herdr.Client { return s.Fake.In(name) }

func (f *Fake) ping(sess string) error {
	if f.Dead || f.DeadSessions[sess] {
		return errors.New("herdr is not running")
	}
	return nil
}

// Ping implements herdr.Client.
func (f *Fake) Ping(context.Context) error { return f.ping("") }

// Ping implements herdr.Client.
func (s session) Ping(context.Context) error { return s.ping(s.name) }

// PaneExists implements herdr.Client.
func (f *Fake) PaneExists(_ context.Context, pane string) bool {
	return f.Panes == nil || f.Panes[pane]
}

// Notify implements herdr.Client.
func (f *Fake) Notify(_ context.Context, title, body string) error {
	f.record("", "notify", title, body)
	return nil
}

// Notify implements herdr.Client.
func (s session) Notify(_ context.Context, title, body string) error {
	s.record(s.name, "notify", title, body)
	return nil
}

// PromptAgent implements herdr.Client.
func (f *Fake) PromptAgent(_ context.Context, pane, text string) error {
	return f.prompt("", pane, text)
}

// PromptAgent implements herdr.Client.
func (s session) PromptAgent(_ context.Context, pane, text string) error {
	return s.prompt(s.name, pane, text)
}

func (f *Fake) prompt(sess, pane, text string) error {
	f.record(sess, "prompt", pane, text)
	if f.FailPrompt {
		return errors.New("agent_blocked")
	}
	return nil
}

// RunInPane implements herdr.Client.
func (f *Fake) RunInPane(_ context.Context, pane, cmd string) error {
	f.record("", "run", pane, cmd)
	return nil
}

// RunInPane implements herdr.Client.
func (s session) RunInPane(_ context.Context, pane, cmd string) error {
	s.record(s.name, "run", pane, cmd)
	return nil
}

// SetPaneTitle implements herdr.Client.
func (f *Fake) SetPaneTitle(_ context.Context, pane, title string) error {
	f.record("", "title", pane, title)
	return nil
}

// SetPaneTitle implements herdr.Client.
func (s session) SetPaneTitle(_ context.Context, pane, title string) error {
	s.record(s.name, "title", pane, title)
	return nil
}

// OpenTab implements herdr.Client. Panes are named "t1:p1", "t2:p1", …
func (f *Fake) OpenTab(_ context.Context, workspace, label, cwd string) (string, error) {
	return f.open("", workspace, label, cwd)
}

// OpenTab implements herdr.Client.
func (s session) OpenTab(_ context.Context, workspace, label, cwd string) (string, error) {
	return s.open(s.name, workspace, label, cwd)
}

func (f *Fake) open(sess, workspace, label, cwd string) (string, error) {
	f.record(sess, "open", workspace, label, cwd)
	if f.FailOpen {
		return "", errors.New("workspace_create_failed")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tabs++
	return fmt.Sprintf("t%d:p1", f.tabs), nil
}

// DescribePane implements herdr.Client.
func (f *Fake) DescribePane(_ context.Context, pane string) (herdr.PaneInfo, error) {
	return f.PaneInfos[pane], nil
}

// LabelPane implements herdr.Client.
func (f *Fake) LabelPane(_ context.Context, pane, label string) error {
	f.record("", "label", pane, label)
	return nil
}

// LabelPane implements herdr.Client.
func (s session) LabelPane(_ context.Context, pane, label string) error {
	s.record(s.name, "label", pane, label)
	return nil
}

// LabelTab implements herdr.Client.
func (f *Fake) LabelTab(_ context.Context, pane, label string) error {
	f.record("", "tablabel", pane, label)
	return nil
}

// LabelTab implements herdr.Client.
func (s session) LabelTab(_ context.Context, pane, label string) error {
	s.record(s.name, "tablabel", pane, label)
	return nil
}

// StartAgent implements herdr.Client.
func (f *Fake) StartAgent(_ context.Context, pane, name, kind string) error {
	f.record("", "agent", pane, name, kind)
	return nil
}

// StartAgent implements herdr.Client.
func (s session) StartAgent(_ context.Context, pane, name, kind string) error {
	s.record(s.name, "agent", pane, name, kind)
	return nil
}

// OpenPluginPane implements herdr.Client.
func (f *Fake) OpenPluginPane(_ context.Context, plugin, entrypoint string) error {
	f.record("", "pluginpane", plugin, entrypoint)
	return nil
}

// OpenPluginPane implements herdr.Client.
func (s session) OpenPluginPane(_ context.Context, plugin, entrypoint string) error {
	s.record(s.name, "pluginpane", plugin, entrypoint)
	return nil
}
