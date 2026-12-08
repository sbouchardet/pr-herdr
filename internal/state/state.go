// Package state persists which PRs are tracked, their pane, and their last snapshot.
//
// Written by both the daemon and one-shot CLI commands (track/untrack), so every
// read-modify-write goes through Update, which holds an flock.
package state

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"

	"github.com/sbouchardet/pr-herdr/internal/github"
)

// Sources of a tracked PR.
const (
	SourceManual     = "manual"     // pr-herdr track, into a pane
	SourceDiscovered = "discovered" // picked in pr-herdr discover
)

// Entry is one tracked PR.
type Entry struct {
	PaneID    string           `json:"pane_id"` // "" = not linked to a pane (notify only)
	Source    string           `json:"source"`
	Snapshot  *github.Snapshot `json:"snapshot"`
	PaneTitle string           `json:"pane_title,omitempty"` // last title pushed to the pane
	Session   string           `json:"session,omitempty"`    // herdr session of the pane; "" = the daemon's
	Workspace string           `json:"workspace,omitempty"`  // label of the pane's workspace; "" = unknown
	// Placed: the PR's pane question is settled (pr-herdr opened a tab for it, or
	// it was tracked by hand), so no tab is opened for it automatically again.
	Placed bool `json:"placed,omitempty"`
	// Discovered: a pr.discovered event is pending for the PR, which this
	// [discover] search brought in. Cleared once the event is delivered.
	Discovered string `json:"discovered,omitempty"`
}

// State is the content of state.json.
type State struct {
	Version int               `json:"version"`
	PRs     map[string]*Entry `json:"prs"` // key: owner/repo#N
	// Baselined: a cycle has run. The first one only records what the searches
	// find, so starting pr-herdr doesn't emit pr.discovered for every PR.
	Baselined bool `json:"baselined,omitempty"`
}

// Store is state.json inside a directory.
type Store struct{ Dir string }

func (s Store) path() string { return filepath.Join(s.Dir, "state.json") }

// Read returns the current state without locking (a consistent snapshot thanks to atomic writes).
func (s Store) Read() (*State, error) {
	raw, err := os.ReadFile(s.path())
	if errors.Is(err, fs.ErrNotExist) {
		return &State{Version: 1, PRs: map[string]*Entry{}}, nil
	}
	if err != nil {
		return nil, err
	}
	st := &State{}
	if err := json.Unmarshal(raw, st); err != nil {
		return nil, fmt.Errorf("corrupt %s: %w", s.path(), err)
	}
	if st.PRs == nil {
		st.PRs = map[string]*Entry{}
	}
	return st, nil
}

// Update runs fn on the state under an exclusive lock and saves it if fn returns nil.
func (s Store) Update(fn func(*State) error) error {
	if err := os.MkdirAll(s.Dir, 0o755); err != nil {
		return err
	}
	lock, err := os.OpenFile(s.path()+".lock", os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return err
	}
	defer func() { _ = lock.Close() }() // closing releases the flock
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	st, err := s.Read()
	if err != nil {
		return err
	}
	if err := fn(st); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path() + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, s.path())
}
