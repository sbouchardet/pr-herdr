// Package rules decides which actions an event triggers (Plan) and performs them (Executor).
// Plan is pure so `poll --dry-run` can show exactly what the daemon would do.
package rules

import (
	"context"
	"fmt"
	"log/slog"
	"regexp"
	"strings"

	"github.com/sbouchardet/pr-herdr/internal/config"
	"github.com/sbouchardet/pr-herdr/internal/diff"
	"github.com/sbouchardet/pr-herdr/internal/github"
	"github.com/sbouchardet/pr-herdr/internal/herdr"
	"github.com/sbouchardet/pr-herdr/internal/notify"
)

// Action is one planned (and, after Execute, performed) delivery.
type Action struct {
	Kind      string     `json:"kind"` // notify | prompt | run
	Event     diff.Event `json:"event"`
	PaneID    string     `json:"pane_id,omitempty"`
	Session   string     `json:"session,omitempty"` // herdr session of PaneID
	Text      string     `json:"text"`
	Notifiers []string   `json:"notifiers,omitempty"` // for notify
	Error     string     `json:"error,omitempty"`     // set by Execute on failure
}

// Describe is a one-line human description, used by poll output.
func (a Action) Describe() string {
	switch a.Kind {
	case config.ActionNotify:
		return fmt.Sprintf("notify via %s: %s", strings.Join(a.Notifiers, ","), a.Text)
	case config.ActionPrompt:
		return fmt.Sprintf("prompt agent in %s: %s", a.where(), a.Text)
	default:
		return fmt.Sprintf("run in %s: %s", a.where(), a.Text)
	}
}

func (a Action) where() string {
	if a.Session != "" {
		return a.Session + "/" + a.PaneID
	}
	return a.PaneID
}

// Plan returns the actions every matching rule (global, plus the PR's repo
// rules) triggers for an event. prompt/run need a pane, so they're skipped for
// unlinked PRs; only_linked skips notify too.
func Plan(cfg *config.Config, ev diff.Event, snap github.Snapshot, paneID, session string) []Action {
	vars := Vars(ev, snap, paneID)
	var out []Action
	for _, r := range cfg.RulesFor(snap.Repo) {
		if !r.Matches(ev.Kind) {
			continue
		}
		if paneID == "" && (r.OnlyLinked || r.Action != config.ActionNotify) {
			continue
		}
		a := Action{Kind: r.Action, Event: ev, PaneID: paneID, Session: session, Text: Render(r.Template, ev.Summary, vars)}
		if r.Action == config.ActionNotify {
			a.Notifiers = r.Notifiers
			if len(a.Notifiers) == 0 {
				a.Notifiers = cfg.Notifiers
			}
		}
		out = append(out, a)
	}
	return out
}

// Vars are the template placeholders.
func Vars(ev diff.Event, snap github.Snapshot, paneID string) map[string]string {
	return map[string]string{
		"kind":    ev.Kind,
		"summary": ev.Summary,
		"actor":   ev.Actor,
		"detail":  ev.Detail,
		"key":     ev.Key,
		"repo":    snap.Repo,
		"number":  fmt.Sprint(snap.Number),
		"title":   snap.Title,
		"url":     snap.URL,
		"pane":    paneID,
	}
}

var placeholder = regexp.MustCompile(`\{(\w+)\}`)

// Render fills {name} placeholders; unknown names render empty. Empty template → fallback.
func Render(template, fallback string, vars map[string]string) string {
	if template == "" {
		return fallback
	}
	return placeholder.ReplaceAllStringFunc(template, func(m string) string {
		return vars[m[1:len(m)-1]]
	})
}

// Executor performs planned actions.
type Executor struct {
	Notifiers        map[string]notify.Notifier
	DefaultNotifiers []string // fallback channel when a prompt can't be delivered
	Herdr            herdr.Client
	Log              *slog.Logger
}

// Execute performs the action and records any failure in a.Error. A failed
// prompt falls back to notifying, so the event isn't silently lost.
func (x *Executor) Execute(ctx context.Context, a *Action, snap github.Snapshot) {
	var err error
	switch a.Kind {
	case config.ActionNotify:
		err = x.notify(ctx, a.Notifiers, a.Text, a.Event, snap, a.PaneID)
	case config.ActionPrompt:
		if err = x.Herdr.In(a.Session).PromptAgent(ctx, a.PaneID, a.Text); err != nil {
			title := fmt.Sprintf("Couldn't prompt pane %s", a.PaneID)
			_ = x.notify(ctx, x.DefaultNotifiers, title, a.Event, snap, a.PaneID)
		}
	case config.ActionRun:
		err = x.Herdr.In(a.Session).RunInPane(ctx, a.PaneID, a.Text)
	}
	if err != nil {
		a.Error = err.Error()
		x.Log.Warn("action failed", "action", a.Kind, "pr", a.Event.Key, "err", err)
	}
}

func (x *Executor) notify(ctx context.Context, names []string, title string, ev diff.Event, snap github.Snapshot, paneID string) error {
	n := notify.Notification{
		Title:  title,
		Body:   fmt.Sprintf("%s — %s", snap.Title, snap.URL),
		Event:  ev,
		PR:     snap,
		PaneID: paneID,
	}
	var errs []string
	for _, name := range names { // one failing notifier doesn't stop the others
		nf, ok := x.Notifiers[name]
		if !ok {
			errs = append(errs, fmt.Sprintf("%s: not configured", name))
			continue
		}
		if err := nf.Notify(ctx, n); err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", name, err))
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("notify: %s", strings.Join(errs, "; "))
	}
	return nil
}
