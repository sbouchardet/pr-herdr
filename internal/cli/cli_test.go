package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/sbouchardet/pr-herdr/internal/daemon"
	"github.com/sbouchardet/pr-herdr/internal/github"
	"github.com/sbouchardet/pr-herdr/internal/herdr/herdrtest"
	"github.com/sbouchardet/pr-herdr/internal/state"
	"github.com/sbouchardet/pr-herdr/internal/tracking"
)

func testEnv(t *testing.T) (*env, *bytes.Buffer) {
	t.Helper()
	dir, err := os.MkdirTemp("", "prh") // short: holds the daemon socket path
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	out := &bytes.Buffer{}
	return &env{herdr: &herdrtest.Fake{}, store: state.Store{Dir: dir}, paths: daemon.Paths{Dir: dir}, stdout: out}, out
}

func run(e *env, args ...string) error {
	root := NewRoot(e)
	root.SetArgs(args)
	root.SetErr(&bytes.Buffer{})
	return root.ExecuteContext(context.Background())
}

func TestTrackRequiresDaemon(t *testing.T) {
	e, _ := testEnv(t)
	err := run(e, "track", "acme/app#7", "--pane", "w1:p1")
	var ee *ExitError
	if !errors.As(err, &ee) || !strings.Contains(ee.Message, "daemon is not running") {
		t.Fatalf("got %v", err)
	}
	st, _ := e.store.Read()
	if len(st.PRs) != 0 {
		t.Fatal("track saved state without the daemon")
	}
}

func TestTrackNeedsPane(t *testing.T) {
	e, _ := testEnv(t)
	t.Setenv("HERDR_PANE_ID", "")
	if err := run(e, "track", "acme/app#7"); err == nil || !strings.Contains(err.Error(), "not inside a herdr pane: pass --pane ID") {
		t.Fatalf("got %v", err)
	}
}

func TestTrackNoPaneFlagIsGone(t *testing.T) {
	e, _ := testEnv(t)
	if err := run(e, "track", "acme/app#7", "--no-pane"); err == nil || !strings.Contains(err.Error(), "unknown flag: --no-pane") {
		t.Fatalf("got %v", err)
	}
}

func TestUntrackKeepsPaneTitle(t *testing.T) {
	e, _ := testEnv(t)
	snap := &github.Snapshot{Repo: "acme/app", Number: 7, State: "OPEN"}
	_ = e.store.Update(func(st *state.State) error {
		st.PRs["acme/app#7"] = &state.Entry{PaneID: "w1:p1", Snapshot: snap}
		return nil
	})
	if err := run(e, "untrack", "acme/app#7"); err != nil {
		t.Fatal(err)
	}
	want := []string{"title | w1:p1 | ⊘ untracked · PR #7 | pr= pr_status="}
	if got := e.herdr.(*herdrtest.Fake).Recorded(); !slices.Equal(got, want) {
		t.Fatalf("herdr calls %q", got)
	}
}

func TestPollWithoutDaemonOnlyWarns(t *testing.T) {
	e, out := testEnv(t)
	err := run(e, "poll")
	var ee *ExitError
	if !errors.As(err, &ee) || !strings.Contains(ee.Message, "--dry-run") || !strings.Contains(ee.Message, "nothing was polled") {
		t.Fatalf("got %v", err)
	}
	if out.Len() != 0 {
		t.Fatalf("unexpected output %q", out.String())
	}
}

func TestUntrackAndList(t *testing.T) {
	e, out := testEnv(t)
	_ = e.store.Update(func(st *state.State) error {
		st.PRs["acme/app#7"] = &state.Entry{PaneID: "w1:p1", Source: state.SourceManual}
		st.PRs["acme/app#8"] = &state.Entry{PaneID: "w1:p1", Source: state.SourceManual}
		st.PRs["acme/lib#1"] = &state.Entry{Source: state.SourceDiscovered}
		return nil
	})
	if err := run(e, "list"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "acme/lib#1") || !strings.Contains(out.String(), "(not polled yet)") {
		t.Fatalf("list output %q", out.String())
	}
	out.Reset()
	if err := run(e, "untrack", "--pane", "w1:p1"); err != nil {
		t.Fatal(err)
	}
	if out.String() != "untracked acme/app#7\nuntracked acme/app#8\n" {
		t.Fatalf("untrack output %q", out.String())
	}
	st, _ := e.store.Read()
	if len(st.PRs) != 1 {
		t.Fatalf("left %v", st.PRs)
	}
}

func TestDaemonStatusExitCode(t *testing.T) {
	e, out := testEnv(t)
	err := run(e, "daemon", "status")
	var ee *ExitError
	if !errors.As(err, &ee) || ee.Code != 1 || out.String() != "not running\n" {
		t.Fatalf("got %v, %q", err, out.String())
	}
}

func TestDaemonStartNeedsHerdr(t *testing.T) {
	e, _ := testEnv(t)
	e.herdr.(*herdrtest.Fake).Dead = true
	if err := run(e, "daemon", "start"); err == nil || !strings.Contains(err.Error(), "alongside herdr") {
		t.Fatalf("got %v", err)
	}
}

func TestDiscoverOutsideHerdrNeedsUI(t *testing.T) {
	e, _ := testEnv(t)
	e.herdr.(*herdrtest.Fake).Dead = true
	if err := run(e, "discover"); err == nil || !strings.Contains(err.Error(), "run it inside herdr, or pass --ui to draw it here") {
		t.Fatalf("got %v", err)
	}
}

func TestDiscoverOpensThePopup(t *testing.T) {
	e, _ := testEnv(t)
	if err := run(e, "discover"); err != nil {
		t.Fatal(err)
	}
	want := []string{"pluginpane | pr-herdr | discover"}
	if got := e.herdr.(*herdrtest.Fake).Recorded(); !slices.Equal(got, want) {
		t.Fatalf("herdr calls %q", got)
	}
}

func TestDiscoverScreenShowsSetupErrors(t *testing.T) {
	e, _ := testEnv(t)
	dir := t.TempDir()
	if err := os.WriteFile(dir+"/config.toml", []byte("[discover]\nenabled = true\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HERDR_PLUGIN_CONFIG_DIR", dir)
	d, tr := e.discoverPorts(context.Background(), discardLogger())
	if _, err := d.Suggest(context.Background()); err == nil || !strings.Contains(err.Error(), "unknown config keys: discover.enabled") {
		t.Fatalf("Suggest: %v", err)
	}
	if _, err := tr.Track(context.Background(), "acme/app#7", tracking.Target{}); err == nil {
		t.Fatal("Track should fail too")
	}
}

func TestCallerSessionIsAbsolute(t *testing.T) {
	for env, want := range map[string]string{"": "default", "default": "default", "work": "work"} {
		t.Setenv("HERDR_SESSION", env)
		if got := callerSession(); got != want {
			t.Errorf("HERDR_SESSION=%q: got %q, want %q", env, got, want)
		}
	}
}
