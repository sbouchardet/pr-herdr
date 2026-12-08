package tracking

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/sbouchardet/pr-herdr/internal/config"
	"github.com/sbouchardet/pr-herdr/internal/diff"
	"github.com/sbouchardet/pr-herdr/internal/github"
)

// Suggestion is a PR a [discover] query found.
type Suggestion struct {
	Key         string
	Query       string // the first query that found it, in config order
	Snapshot    github.Snapshot
	Tracked     *Location          // nil = not tracked
	Destination config.Destination // where Track would open it; StartPrompt is rendered for this PR
}

// Discoverer lists the PRs worth tracking.
type Discoverer interface {
	Suggest(ctx context.Context) ([]Suggestion, error)
}

const maxConcurrentFetches = 8

// Discovery implements Discoverer.
type Discovery struct {
	Cfg   *config.Config
	GH    PRSource
	Store TrackedStore
}

// Suggest runs the [discover] queries and returns the open PRs they find,
// grouped by query in config order. When some searches fail it returns the others' PRs
// with the failures as the error; when every search fails, only the error.
func (d *Discovery) Suggest(ctx context.Context) ([]Suggestion, error) {
	var keys []string
	query := map[string]string{}
	var errs []error
	answered := 0
	for _, q := range d.Cfg.Queries {
		found, err := d.GH.SearchPRs(ctx, q)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		answered++
		for _, k := range found {
			if _, seen := query[k]; !seen {
				query[k] = q
				keys = append(keys, k)
			}
		}
	}
	if answered == 0 && len(errs) > 0 {
		return nil, errors.Join(errs...)
	}

	st, err := d.Store.Read()
	if err != nil {
		return nil, err
	}
	snaps, err := d.fetchAll(ctx, keys)
	if err != nil {
		errs = append(errs, err)
	}

	out := make([]Suggestion, 0, len(keys))
	for i, k := range keys {
		snap := snaps[i]
		if snap == nil || !trackable(*snap) {
			continue
		}
		s := Suggestion{Key: k, Query: query[k], Snapshot: *snap, Destination: d.Cfg.DestinationFor(snap.Repo)}
		s.Destination.StartPrompt = diff.Render(s.Destination.StartPrompt, "", diff.Vars(diff.Event{Key: k, Actor: snap.Author}, *snap, ""))
		if e, ok := st.PRs[k]; ok && e.PaneID != "" {
			s.Tracked = &Location{Session: e.Session, Workspace: e.Workspace, PaneID: e.PaneID}
		}
		out = append(out, s)
	}
	return out, errors.Join(errs...)
}

func (d *Discovery) fetchAll(ctx context.Context, keys []string) ([]*github.Snapshot, error) {
	snaps := make([]*github.Snapshot, len(keys))
	errs := make([]error, len(keys))
	slots := make(chan struct{}, maxConcurrentFetches)
	var wg sync.WaitGroup
	for i, k := range keys {
		wg.Add(1)
		slots <- struct{}{}
		go func() {
			defer func() { <-slots; wg.Done() }()
			snap, err := d.GH.FetchPR(ctx, k)
			if err != nil {
				err = fmt.Errorf("fetch %s: %w", k, err)
			}
			snaps[i], errs[i] = snap, err
		}()
	}
	wg.Wait()
	var failed []error
	for _, err := range errs {
		if err != nil {
			failed = append(failed, err)
		}
	}
	if len(failed) == 0 {
		return snaps, nil
	}
	return snaps, fmt.Errorf("%d PRs failed to load: %w", len(failed), failed[0])
}
