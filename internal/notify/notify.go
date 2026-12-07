// Package notify defines the Notifier interface and the registry of implementations.
//
// To add an output (OS notification, Slack, webhook…): implement Notifier and
// register a Factory under a name in init(). Users then enable it by name in
// config.toml ([notify] notifiers, or a rule's notifiers). Nothing else changes.
package notify

import (
	"context"
	"fmt"
	"sort"

	"github.com/sbouchardet/pr-herdr/internal/diff"
	"github.com/sbouchardet/pr-herdr/internal/github"
	"github.com/sbouchardet/pr-herdr/internal/herdr"
)

// Notification is what a notifier receives.
type Notification struct {
	Title  string          // rendered rule template, or the event summary
	Body   string          // PR title and URL
	Event  diff.Event      // kind, PR key, actor…
	PR     github.Snapshot // current PR state
	PaneID string          // "" when the PR isn't linked to a pane
}

// Notifier delivers a notification somewhere.
type Notifier interface {
	Name() string
	Notify(ctx context.Context, n Notification) error
}

// Deps are the shared services a notifier may need.
type Deps struct {
	Herdr herdr.Client
}

// Factory builds a notifier.
type Factory func(Deps) (Notifier, error)

var registry = map[string]Factory{}

// Register makes a notifier available by name. Call from init().
func Register(name string, f Factory) {
	if _, dup := registry[name]; dup {
		panic("notify: duplicate notifier " + name)
	}
	registry[name] = f
}

// Available lists registered notifier names.
func Available() []string {
	names := make([]string, 0, len(registry))
	for n := range registry {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// Build instantiates the named notifiers; an unknown name is an error.
func Build(names []string, deps Deps) (map[string]Notifier, error) {
	out := make(map[string]Notifier, len(names))
	for _, name := range names {
		if _, done := out[name]; done {
			continue
		}
		f, ok := registry[name]
		if !ok {
			return nil, fmt.Errorf("unknown notifier %q (available: %v)", name, Available())
		}
		n, err := f(deps)
		if err != nil {
			return nil, fmt.Errorf("notifier %q: %w", name, err)
		}
		out[name] = n
	}
	return out, nil
}
