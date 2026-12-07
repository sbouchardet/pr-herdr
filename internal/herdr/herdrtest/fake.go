// Package herdrtest provides a recording fake of herdr.Client for tests.
package herdrtest

import (
	"context"
	"errors"
	"strings"
	"sync"
)

// Fake records calls. Set Dead to make Ping fail, Panes to restrict PaneExists,
// FailPrompt to make PromptAgent fail.
type Fake struct {
	mu         sync.Mutex
	Calls      []string
	Dead       bool
	Panes      map[string]bool // nil = every pane exists
	FailPrompt bool
}

func (f *Fake) record(parts ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Calls = append(f.Calls, strings.Join(parts, " | "))
}

// Recorded returns a copy of the calls so far.
func (f *Fake) Recorded() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.Calls...)
}

// Ping implements herdr.Client.
func (f *Fake) Ping(context.Context) error {
	if f.Dead {
		return errors.New("herdr is not running")
	}
	return nil
}

// PaneExists implements herdr.Client.
func (f *Fake) PaneExists(_ context.Context, pane string) bool {
	return f.Panes == nil || f.Panes[pane]
}

// Notify implements herdr.Client.
func (f *Fake) Notify(_ context.Context, title, body string) error {
	f.record("notify", title, body)
	return nil
}

// PromptAgent implements herdr.Client.
func (f *Fake) PromptAgent(_ context.Context, pane, text string) error {
	f.record("prompt", pane, text)
	if f.FailPrompt {
		return errors.New("agent_blocked")
	}
	return nil
}

// RunInPane implements herdr.Client.
func (f *Fake) RunInPane(_ context.Context, pane, cmd string) error {
	f.record("run", pane, cmd)
	return nil
}

// SetPaneTitle implements herdr.Client.
func (f *Fake) SetPaneTitle(_ context.Context, pane, title string) error {
	f.record("title", pane, title)
	return nil
}
