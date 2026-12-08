package herdr

import (
	"bufio"
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func fakeHerdrSocket(t *testing.T, answer string) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "hrd")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	path := filepath.Join(dir, "herdr.sock")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			line, _ := bufio.NewReader(conn).ReadString('\n')
			if strings.Contains(line, `"method":"ping"`) {
				_, _ = conn.Write([]byte(answer + "\n"))
			}
			_ = conn.Close()
		}
	}()
	return path
}

func TestPing(t *testing.T) {
	t.Setenv("HERDR_SOCKET_PATH", fakeHerdrSocket(t, `{"id":"pr-herdr-ping","result":{"type":"pong"}}`))
	if err := (CLI{}).Ping(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestPingBadAnswer(t *testing.T) {
	t.Setenv("HERDR_SOCKET_PATH", fakeHerdrSocket(t, `{"id":"x","error":{"code":"busy"}}`))
	if err := (CLI{}).Ping(context.Background()); err == nil {
		t.Fatal("expected error")
	}
}

func TestPingNoHerdr(t *testing.T) {
	t.Setenv("HERDR_SOCKET_PATH", filepath.Join(t.TempDir(), "nope.sock"))
	if err := (CLI{}).Ping(context.Background()); err == nil || !strings.Contains(err.Error(), "not running") {
		t.Fatalf("got %v", err)
	}
}

func TestSocketPath(t *testing.T) {
	t.Setenv("HERDR_SOCKET_PATH", "")
	t.Setenv("HERDR_SESSION", "work")
	if p := SocketPath(); !strings.HasSuffix(p, filepath.Join("herdr", "sessions", "work", "herdr.sock")) {
		t.Fatalf("got %s", p)
	}
}

// fakeHerdrBin is a herdr executable that logs "$HERDR_SOCKET_PATH|args" and
// answers like herdr 0.9.5 for the commands OpenTab, DescribePane, LabelPane and
// LabelTab use. Its panes run claude in tab w1:t2, shared by w1:p5 and w1:p6.
func fakeHerdrBin(t *testing.T, workspaces string) (bin, log string) {
	t.Helper()
	dir := t.TempDir()
	log = filepath.Join(dir, "calls")
	bin = filepath.Join(dir, "herdr")
	script := `#!/bin/sh
echo "$HERDR_SOCKET_PATH|$*" >> ` + log + `
case "$1 $2" in
"workspace list") echo '{"id":"x","result":{"type":"workspace_list","workspaces":` + workspaces + `}}' ;;
"tab create") echo '{"id":"x","result":{"type":"tab_created","tab":{"tab_id":"w1:t2"},"root_pane":{"pane_id":"w1:p5"}}}' ;;
"workspace create") echo '{"id":"x","result":{"type":"workspace_created","workspace":{"workspace_id":"w2"},"tab":{"tab_id":"w2:t1"},"root_pane":{"pane_id":"w2:p1"}}}' ;;
"pane get") echo '{"id":"x","result":{"type":"pane_info","pane":{"pane_id":"'"$3"'","workspace_id":"w1","tab_id":"w1:t2","agent":"claude"}}}' ;;
"pane list") echo '{"id":"x","result":{"type":"pane_list","panes":[{"pane_id":"w1:p4","tab_id":"w1:t1"},{"pane_id":"w1:p5","tab_id":"w1:t2"},{"pane_id":"w1:p6","tab_id":"w1:t2"}]}}' ;;
"tab rename") echo '{"id":"x","result":{"type":"tab_renamed"}}' ;;
"pane rename") echo '{"id":"x","result":{"type":"pane_renamed"}}' ;;
"agent start") echo '{"id":"x","error":{"code":"'"${AGENT_START_CODE:-agent_start_timeout}"'","message":"not ready"}}'; exit 1 ;;
esac
`
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin, log
}

func readCalls(t *testing.T, log string) []string {
	t.Helper()
	raw, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(raw)), "\n")
}

func TestOpenTabInExistingWorkspace(t *testing.T) {
	t.Setenv("HERDR_SOCKET_PATH", "")
	bin, log := fakeHerdrBin(t, `[{"workspace_id":"w1","label":"app PRs"}]`)
	pane, err := CLI{Bin: bin}.In("work").OpenTab(context.Background(), "app PRs", "acme/app#7", "/src")
	if err != nil || pane != "w1:p5" {
		t.Fatalf("got %q, %v", pane, err)
	}
	sock := SessionSocket("work")
	want := []string{
		sock + "|workspace list",
		sock + "|tab create --workspace w1 --label acme/app#7 --cwd /src --no-focus",
	}
	if got := readCalls(t, log); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("calls\n got %q\nwant %q", got, want)
	}
}

func TestOpenTabCreatesWorkspace(t *testing.T) {
	t.Setenv("HERDR_SOCKET_PATH", "")
	bin, log := fakeHerdrBin(t, `[]`)
	pane, err := CLI{Bin: bin}.OpenTab(context.Background(), "app PRs", "acme/app#7", "")
	if err != nil || pane != "w2:p1" {
		t.Fatalf("got %q, %v", pane, err)
	}
	want := []string{
		"|workspace list",
		"|workspace create --label app PRs --no-focus",
		"|tab rename w2:t1 acme/app#7",
	}
	if got := readCalls(t, log); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("calls\n got %q\nwant %q", got, want)
	}
}

func TestHerdrErrorAnswer(t *testing.T) {
	bin, _ := fakeHerdrBin(t, `[]`)
	err := CLI{Bin: bin}.StartAgent(context.Background(), "w1:p1", "app#7", "claude")
	if err == nil || !strings.Contains(err.Error(), "agent_start_timeout: not ready") {
		t.Fatalf("got %v", err)
	}
}

func TestSessionSocket(t *testing.T) {
	if !strings.HasSuffix(SessionSocket("default"), filepath.Join("herdr", "herdr.sock")) {
		t.Error(SessionSocket("default"))
	}
	if c, ok := (CLI{}).In("").(CLI); !ok || c.Socket != "" {
		t.Error(`In("") must keep the client's own socket`)
	}
}

func TestOpenPluginPane(t *testing.T) {
	t.Setenv("HERDR_SOCKET_PATH", "")
	bin, log := fakeHerdrBin(t, `[]`)
	if err := (CLI{Bin: bin}).OpenPluginPane(context.Background(), "pr-herdr", "discover"); err != nil {
		t.Fatal(err)
	}
	want := "|plugin pane open --plugin pr-herdr --entrypoint discover --focus"
	if got := readCalls(t, log); len(got) != 1 || got[0] != want {
		t.Fatalf("calls %q", got)
	}
}

func TestInOwnSessionKeepsTheEnvSocket(t *testing.T) {
	t.Setenv("HERDR_SOCKET_PATH", "/tmp/isolated.sock")
	for _, env := range []string{"", "default", "work"} {
		t.Setenv("HERDR_SESSION", env)
		own := env
		if own == "" {
			own = "default"
		}
		if got := (CLI{}).In(own).(CLI); got.Socket != "" {
			t.Errorf("HERDR_SESSION=%q: In(%q) targets %s, not the env's socket", env, own, got.Socket)
		}
	}
	t.Setenv("HERDR_SESSION", "work")
	if got := (CLI{}).In("default").(CLI); got.Socket != SessionSocket("default") {
		t.Errorf("In(default) from work targets %q", got.Socket)
	}
}

func TestDescribePane(t *testing.T) {
	t.Setenv("HERDR_SOCKET_PATH", "")
	bin, _ := fakeHerdrBin(t, `[{"workspace_id":"w0","label":"misc"},{"workspace_id":"w1","label":"app PRs"}]`)
	got, err := CLI{Bin: bin}.DescribePane(context.Background(), "w1:p5")
	want := PaneInfo{Workspace: "app PRs", Agent: "claude", TabPanes: []string{"w1:p5", "w1:p6"}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, %v", got, err)
	}
}

func TestDescribePaneKeepsTheAgentWhenTheWorkspaceIsUnknown(t *testing.T) {
	t.Setenv("HERDR_SOCKET_PATH", "")
	bin, _ := fakeHerdrBin(t, `[{"workspace_id":"w0","label":"misc"}]`)
	got, err := CLI{Bin: bin}.DescribePane(context.Background(), "w1:p5")
	if err == nil || got.Agent != "claude" || got.Workspace != "" {
		t.Fatalf("got %+v, %v", got, err)
	}
}

func TestStartAgentInABusyPaneIsErrPaneBusy(t *testing.T) {
	t.Setenv("HERDR_SOCKET_PATH", "")
	for code, busy := range map[string]bool{"agent_pane_busy": true, "agent_start_timeout": false} {
		t.Setenv("AGENT_START_CODE", code)
		bin, _ := fakeHerdrBin(t, `[]`)
		err := CLI{Bin: bin}.StartAgent(context.Background(), "w1:p5", "app-7", "claude")
		if err == nil || errors.Is(err, ErrPaneBusy) != busy {
			t.Errorf("%s: got %v", code, err)
		}
	}
}

func TestLabelPaneRenamesThePane(t *testing.T) {
	t.Setenv("HERDR_SOCKET_PATH", "")
	bin, log := fakeHerdrBin(t, `[]`)
	if err := (CLI{Bin: bin}).LabelPane(context.Background(), "w1:p5", "acme/app#7"); err != nil {
		t.Fatal(err)
	}
	if got := readCalls(t, log); !slices.Equal(got, []string{"|pane rename w1:p5 acme/app#7"}) {
		t.Fatalf("calls %q", got)
	}
}

func TestLabelTabRenamesThePanesTab(t *testing.T) {
	t.Setenv("HERDR_SOCKET_PATH", "")
	bin, log := fakeHerdrBin(t, `[]`)
	if err := (CLI{Bin: bin}).LabelTab(context.Background(), "w1:p5", "acme/app#3, acme/app#7"); err != nil {
		t.Fatal(err)
	}
	want := []string{"|pane get w1:p5", "|tab rename w1:t2 acme/app#3, acme/app#7"}
	if got := readCalls(t, log); !slices.Equal(got, want) {
		t.Fatalf("calls %q", got)
	}
}
