// Package herdr drives a running herdr through its CLI.
//
// herdr's plugin docs recommend the CLI (HERDR_BIN_PATH) over the raw socket.
// The one exception is Ping, which talks to the socket directly: it is a
// documented `ping` method and the cheapest reliable "is herdr alive?" check.
package herdr

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/sbouchardet/pr-herdr/internal/config"
)

// Client is what the rest of the program needs from herdr. Faked in tests.
type Client interface {
	Ping(ctx context.Context) error
	PaneExists(ctx context.Context, paneID string) bool
	Notify(ctx context.Context, title, body string) error
	PromptAgent(ctx context.Context, paneID, text string) error
	RunInPane(ctx context.Context, paneID, command string) error
	SetPaneTitle(ctx context.Context, paneID, title string) error
	// OpenTab opens a tab labelled label in the workspace labelled workspace
	// (created if missing), with cwd as its directory, and returns its pane id.
	OpenTab(ctx context.Context, workspace, label, cwd string) (paneID string, err error)
	// DescribePane returns the agent, tab panes and workspace label of a pane. When
	// a later lookup fails, the error comes with the fields already read.
	DescribePane(ctx context.Context, paneID string) (PaneInfo, error)
	// LabelPane renames the pane.
	LabelPane(ctx context.Context, paneID, label string) error
	// LabelTab renames the tab the pane is in.
	LabelTab(ctx context.Context, paneID, label string) error
	// StartAgent starts an agent of the given kind in a pane at a shell prompt.
	StartAgent(ctx context.Context, paneID, name, kind string) error
	// OpenPluginPane opens a pane entrypoint of a plugin with the placement its manifest sets, focused.
	OpenPluginPane(ctx context.Context, plugin, entrypoint string) error
	// In returns a client for a named herdr session ("" = this client's own).
	In(session string) Client
}

// ErrPaneBusy means the pane is not at a free shell prompt (herdr's agent_pane_busy).
var ErrPaneBusy = errors.New("pane is not a free shell")

// CLI implements Client with the herdr executable.
type CLI struct {
	Bin    string // "" = resolve with config.HerdrBin at call time
	Socket string // "" = herdr's own resolution (SocketPath)
}

// In implements Client: every call then targets that session's socket. The
// client's own session ("" or the one HERDR_SESSION names, "default" when unset)
// keeps the client, so HERDR_SOCKET_PATH still applies to it.
func (c CLI) In(session string) Client {
	if session == "" || session == cmp.Or(os.Getenv("HERDR_SESSION"), config.DefaultSession) {
		return c
	}
	return CLI{Bin: c.Bin, Socket: SessionSocket(session)}
}

func (c CLI) run(ctx context.Context, args ...string) error {
	_, err := c.call(ctx, 30*time.Second, args...)
	return err
}

// call runs herdr and returns the "result" of its JSON answer.
func (c CLI) call(ctx context.Context, timeout time.Duration, args ...string) (json.RawMessage, error) {
	bin := c.Bin
	if bin == "" {
		bin = config.HerdrBin()
	}
	if bin == "" {
		return nil, fmt.Errorf("herdr not found (HERDR_BIN_PATH unset and not in PATH)")
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	if c.Socket != "" {
		cmd.Env = append(os.Environ(), "HERDR_SOCKET_PATH="+c.Socket)
	}
	out, err := cmd.Output()
	name := strings.Join(args[:min(2, len(args))], " ")
	var resp struct {
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	jsonErr := json.Unmarshal(out, &resp)
	switch {
	case jsonErr == nil && resp.Error != nil && resp.Error.Code == "agent_pane_busy":
		return nil, fmt.Errorf("herdr %s: %w: %s", name, ErrPaneBusy, resp.Error.Message)
	case jsonErr == nil && resp.Error != nil:
		return nil, fmt.Errorf("herdr %s: %s: %s", name, resp.Error.Code, resp.Error.Message)
	case err != nil:
		var stderr string
		if ee, ok := err.(*exec.ExitError); ok {
			stderr = strings.TrimSpace(string(ee.Stderr))
		}
		return nil, fmt.Errorf("herdr %s: %w: %s", name, err, strings.TrimSpace(string(out)+" "+stderr))
	}
	return resp.Result, nil
}

// OpenTab implements Client.
func (c CLI) OpenTab(ctx context.Context, workspace, label, cwd string) (string, error) {
	workspaces, err := c.workspaces(ctx)
	if err != nil {
		return "", err
	}
	var created struct {
		Tab struct {
			ID string `json:"tab_id"`
		} `json:"tab"`
		RootPane struct {
			ID string `json:"pane_id"`
		} `json:"root_pane"`
	}
	withCwd := func(args ...string) []string {
		if cwd != "" {
			args = append(args, "--cwd", cwd)
		}
		return append(args, "--no-focus")
	}
	for _, w := range workspaces {
		if w.Label == workspace {
			res, err := c.call(ctx, 30*time.Second, withCwd("tab", "create", "--workspace", w.ID, "--label", label)...)
			if err != nil {
				return "", err
			}
			if err := json.Unmarshal(res, &created); err != nil || created.RootPane.ID == "" {
				return "", fmt.Errorf("herdr tab create: unexpected answer %s", res)
			}
			return created.RootPane.ID, nil
		}
	}
	// A new workspace comes with a first tab: use it for this PR.
	res, err := c.call(ctx, 30*time.Second, withCwd("workspace", "create", "--label", workspace)...)
	if err != nil {
		return "", err
	}
	if err := json.Unmarshal(res, &created); err != nil || created.RootPane.ID == "" {
		return "", fmt.Errorf("herdr workspace create: unexpected answer %s", res)
	}
	if err := c.run(ctx, "tab", "rename", created.Tab.ID, label); err != nil {
		return "", err
	}
	return created.RootPane.ID, nil
}

// PaneInfo is what DescribePane reads about a pane.
type PaneInfo struct {
	Workspace string   // label of the pane's workspace
	Agent     string   // kind of the agent running in the pane; "" = none
	TabPanes  []string // ids of the panes in the pane's tab, the pane included
}

type paneGet struct {
	Pane struct {
		WorkspaceID string `json:"workspace_id"`
		TabID       string `json:"tab_id"`
		Agent       string `json:"agent"`
	} `json:"pane"`
}

func (c CLI) pane(ctx context.Context, paneID string) (paneGet, error) {
	var info paneGet
	res, err := c.call(ctx, 30*time.Second, "pane", "get", paneID)
	if err != nil {
		return info, err
	}
	if err := json.Unmarshal(res, &info); err != nil || info.Pane.WorkspaceID == "" || info.Pane.TabID == "" {
		return info, fmt.Errorf("herdr pane get: unexpected answer %s", res)
	}
	return info, nil
}

// DescribePane implements Client.
func (c CLI) DescribePane(ctx context.Context, paneID string) (PaneInfo, error) {
	info, err := c.pane(ctx, paneID)
	if err != nil {
		return PaneInfo{}, err
	}
	described := PaneInfo{Agent: info.Pane.Agent}
	res, err := c.call(ctx, 30*time.Second, "pane", "list", "--workspace", info.Pane.WorkspaceID)
	if err != nil {
		return described, err
	}
	var list struct {
		Panes []struct {
			ID    string `json:"pane_id"`
			TabID string `json:"tab_id"`
		} `json:"panes"`
	}
	if err := json.Unmarshal(res, &list); err != nil {
		return described, fmt.Errorf("herdr pane list: %w", err)
	}
	for _, p := range list.Panes {
		if p.TabID == info.Pane.TabID {
			described.TabPanes = append(described.TabPanes, p.ID)
		}
	}
	workspaces, err := c.workspaces(ctx)
	if err != nil {
		return described, err
	}
	for _, w := range workspaces {
		if w.ID == info.Pane.WorkspaceID {
			described.Workspace = w.Label
			return described, nil
		}
	}
	return described, fmt.Errorf("herdr: pane %s is in workspace %s, which workspace list doesn't show", paneID, info.Pane.WorkspaceID)
}

// LabelPane implements Client.
func (c CLI) LabelPane(ctx context.Context, paneID, label string) error {
	return c.run(ctx, "pane", "rename", paneID, label)
}

// LabelTab implements Client.
func (c CLI) LabelTab(ctx context.Context, paneID, label string) error {
	info, err := c.pane(ctx, paneID)
	if err != nil {
		return err
	}
	return c.run(ctx, "tab", "rename", info.Pane.TabID, label)
}

type workspace struct {
	ID    string `json:"workspace_id"`
	Label string `json:"label"`
}

func (c CLI) workspaces(ctx context.Context) ([]workspace, error) {
	res, err := c.call(ctx, 30*time.Second, "workspace", "list")
	if err != nil {
		return nil, err
	}
	var list struct {
		Workspaces []workspace `json:"workspaces"`
	}
	if err := json.Unmarshal(res, &list); err != nil {
		return nil, fmt.Errorf("herdr workspace list: %w", err)
	}
	return list.Workspaces, nil
}

// StartAgent implements Client. herdr waits for the agent to be ready, hence the long timeout.
func (c CLI) StartAgent(ctx context.Context, paneID, name, kind string) error {
	_, err := c.call(ctx, 2*time.Minute, "agent", "start", name, "--kind", kind, "--pane", paneID, "--timeout", "90000")
	return err
}

// OpenPluginPane implements Client.
func (c CLI) OpenPluginPane(ctx context.Context, plugin, entrypoint string) error {
	return c.run(ctx, "plugin", "pane", "open", "--plugin", plugin, "--entrypoint", entrypoint, "--focus")
}

// PaneExists reports whether herdr knows the pane.
func (c CLI) PaneExists(ctx context.Context, paneID string) bool {
	return c.run(ctx, "pane", "get", paneID) == nil
}

// Notify shows a herdr notification.
func (c CLI) Notify(ctx context.Context, title, body string) error {
	args := []string{"notification", "show", title, "--sound", "request"}
	if body != "" {
		args = append(args, "--body", body)
	}
	return c.run(ctx, args...)
}

// PromptAgent sends a prompt to the agent in a pane (fails if there's no agent or it's blocked).
func (c CLI) PromptAgent(ctx context.Context, paneID, text string) error {
	return c.run(ctx, "agent", "prompt", paneID, text)
}

// RunInPane types a command plus Enter into a pane.
func (c CLI) RunInPane(ctx context.Context, paneID, command string) error {
	return c.run(ctx, "pane", "run", paneID, command)
}

// SetPaneTitle reports display metadata for the pane.
func (c CLI) SetPaneTitle(ctx context.Context, paneID, title string) error {
	return c.run(ctx, "pane", "report-metadata", paneID, "--source", config.PluginID, "--title", title)
}

// Ping checks that herdr's API socket answers.
func (c CLI) Ping(ctx context.Context) error {
	path := c.Socket
	if path == "" {
		path = SocketPath()
	}
	d := net.Dialer{Timeout: 3 * time.Second}
	conn, err := d.DialContext(ctx, "unix", path)
	if err != nil {
		return fmt.Errorf("herdr is not running (socket %s): %w", path, err)
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err := conn.Write([]byte(`{"id":"pr-herdr-ping","method":"ping","params":{}}` + "\n")); err != nil {
		return fmt.Errorf("herdr ping: %w", err)
	}
	line, err := bufio.NewReader(conn).ReadBytes('\n')
	if err != nil {
		return fmt.Errorf("herdr ping: %w", err)
	}
	var resp struct {
		Result *struct {
			Type string `json:"type"`
		} `json:"result"`
	}
	if err := json.Unmarshal(line, &resp); err != nil || resp.Result == nil || resp.Result.Type != "pong" {
		return fmt.Errorf("herdr ping: unexpected answer %q", strings.TrimSpace(string(line)))
	}
	return nil
}

// SessionSocket is the API socket of a named herdr session ("default" is the main one).
func SessionSocket(session string) string {
	home, _ := os.UserHomeDir()
	base := filepath.Join(home, ".config", "herdr")
	if session == "default" {
		return filepath.Join(base, "herdr.sock")
	}
	return filepath.Join(base, "sessions", session, "herdr.sock")
}

// SocketPath follows herdr's resolution: HERDR_SOCKET_PATH, HERDR_SESSION, default.
func SocketPath() string {
	if p := os.Getenv("HERDR_SOCKET_PATH"); p != "" {
		return p
	}
	if s := os.Getenv("HERDR_SESSION"); s != "" {
		return SessionSocket(s)
	}
	return SessionSocket("default")
}
