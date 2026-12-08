// Package state persists which PRs are tracked, their pane, and their last snapshot.
//
// Written by both the daemon and one-shot commands (track, untrack, discover), so every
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
	PaneID    string           `json:"pane_id"` // "" = none: the next cycle untracks the PR
	Source    string           `json:"source"`
	Snapshot  *github.Snapshot `json:"snapshot"`
	PaneTitle string           `json:"pane_title,omitempty"` // last title pushed to the pane
	Session   string           `json:"session,omitempty"`    // herdr session of the pane; "" (written by 0.1) = the daemon's
	Workspace string           `json:"workspace,omitempty"`  // label of the pane's workspace; "" = unknown
}

// State is the content of state.json.
type State struct {
	Version int               `json:"version"`
	PRs     map[string]*Entry `json:"prs"` // key: owner/repo#N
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
