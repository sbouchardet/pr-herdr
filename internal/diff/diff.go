// Package diff turns two snapshots of the same PR into events. Pure, no I/O.
package diff

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/sbouchardet/pr-herdr/internal/github"
)

// Kinds lists every event kind, matchable in config rules (exact, "prefix.*" or "*").
// Keep in sync with Diff, Discovered, the README and config.example.toml.
var Kinds = []string{
	"pr.discovered",
	"review.approved",
	"review.changes_requested",
	"review.commented",
	"review.dismissed",
	"review.requested",
	"comment.added",
	"ci.passed",
	"ci.failed",
	"pr.pushed",
	"pr.conflict",
	"pr.merged",
	"pr.closed",
	"pr.reopened",
}

var reviewKinds = map[string]string{
	"APPROVED":          "review.approved",
	"CHANGES_REQUESTED": "review.changes_requested",
	"COMMENTED":         "review.commented",
	"DISMISSED":         "review.dismissed",
}

// Event is something that happened to a PR between two polls.
type Event struct {
	Kind    string `json:"kind"`
	Key     string `json:"key"`     // owner/repo#N
	Summary string `json:"summary"` // one human-readable line
	Actor   string `json:"actor,omitempty"`
	Detail  string `json:"detail,omitempty"`
}

// Discovered is the event of a PR a [discover] search just brought in. query is
// the search that found it.
func Discovered(key string, s github.Snapshot, query string) Event {
	return Event{
		Kind:    "pr.discovered",
		Key:     key,
		Summary: fmt.Sprintf("New PR %s by %s: %s", s.Ref(), s.Author, s.Title),
		Actor:   s.Author,
		Detail:  query,
	}
}

// Diff returns the events between old and new. A nil old is the first snapshot
// (a baseline): no events.
func Diff(key string, old *github.Snapshot, new github.Snapshot) []Event {
	if old == nil {
		return nil
	}
	var events []Event
	ref := new.Ref()
	add := func(kind, summary, actor, detail string) {
		events = append(events, Event{Kind: kind, Key: key, Summary: summary, Actor: actor, Detail: detail})
	}

	seen := map[string]bool{}
	for _, r := range old.Reviews {
		seen[r.ID] = true
	}
	for _, r := range new.Reviews {
		if seen[r.ID] {
			continue
		}
		if kind, ok := reviewKinds[r.State]; ok {
			verb := strings.ReplaceAll(strings.SplitN(kind, ".", 2)[1], "_", " ")
			add(kind, fmt.Sprintf("%s %s %s", r.Author, verb, ref), r.Author, "")
		}
	}

	requested := map[string]bool{}
	for _, r := range old.ReviewRequests {
		requested[r] = true
	}
	for _, r := range new.ReviewRequests { // already sorted
		if !requested[r] {
			add("review.requested", fmt.Sprintf("Review requested from %s on %s", r, ref), r, "")
		}
	}

	if delta := new.CommentCount - old.CommentCount; delta > 0 {
		add("comment.added", fmt.Sprintf("%d new comment(s) on %s", delta, ref), "", fmt.Sprint(delta))
	}

	if old.HeadSHA != "" && new.HeadSHA != old.HeadSHA {
		add("pr.pushed", "New commits pushed to "+ref, "", new.HeadSHA)
	}

	if new.CI != old.CI {
		switch new.CI {
		case "SUCCESS":
			add("ci.passed", "CI passed on "+ref, "", "")
		case "FAILURE", "ERROR":
			add("ci.failed", "CI failed on "+ref, "", "")
		}
	}

	if new.Mergeable == "CONFLICTING" && old.Mergeable != "CONFLICTING" {
		add("pr.conflict", ref+" has merge conflicts", "", "")
	}

	if new.State != old.State {
		switch new.State {
		case "MERGED":
			add("pr.merged", ref+" was merged", "", "")
		case "CLOSED":
			add("pr.closed", ref+" was closed", "", "")
		case "OPEN":
			add("pr.reopened", ref+" was reopened", "", "")
		}
	}
	return events
}

// StatusLine is the short PR status shown as the pane title, e.g. "PR #12 · approved · CI ✓".
func StatusLine(s github.Snapshot) string {
	parts := []string{fmt.Sprintf("PR #%d", s.Number)}
	if s.State != "OPEN" {
		parts = append(parts, strings.ToLower(s.State))
		return strings.Join(parts, " · ")
	}
	if s.Draft {
		parts = append(parts, "draft")
	}
	if s.ReviewDecision != "" {
		parts = append(parts, strings.ReplaceAll(strings.ToLower(s.ReviewDecision), "_", " "))
	}
	switch s.CI {
	case "":
	case "SUCCESS":
		parts = append(parts, "CI ✓")
	case "FAILURE", "ERROR":
		parts = append(parts, "CI ✗")
	default:
		parts = append(parts, "CI …")
	}
	if s.Mergeable == "CONFLICTING" {
		parts = append(parts, "conflict")
	}
	return strings.Join(parts, " · ")
}

// Vars are the template placeholders.
func Vars(ev Event, snap github.Snapshot, paneID string) map[string]string {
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
