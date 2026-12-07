package state

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func TestConcurrentUpdatesDontLoseWrites(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := s.Update(func(st *State) error {
				st.PRs[fmt.Sprintf("acme/app#%d", i)] = &Entry{Source: SourceManual}
				return nil
			})
			if err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	st, err := s.Read()
	if err != nil || len(st.PRs) != 20 {
		t.Fatalf("got %d PRs, %v", len(st.PRs), err)
	}
}

func TestFailedUpdateIsNotSaved(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	_ = s.Update(func(st *State) error {
		st.PRs["x/y#1"] = &Entry{}
		return fmt.Errorf("nope")
	})
	st, _ := s.Read()
	if len(st.PRs) != 0 {
		t.Fatal("state saved despite error")
	}
}

// state.json with null fields (pane_id, review_decision, ci) must still load.
func TestReadsNullFields(t *testing.T) {
	dir := t.TempDir()
	raw := `{"version":1,"prs":{"acme/app#7":{"pane_id":null,"source":"discovered","snapshot":{"repo":"acme/app","number":7,"review_decision":null,"ci":null}}}}`
	if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	st, err := Store{Dir: dir}.Read()
	if err != nil {
		t.Fatal(err)
	}
	e := st.PRs["acme/app#7"]
	if e.PaneID != "" || e.Snapshot.Number != 7 || e.Snapshot.CI != "" {
		t.Fatalf("got %+v", e)
	}
}
