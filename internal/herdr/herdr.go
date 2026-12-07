// Package herdr drives a running herdr through its CLI.
//
// herdr's plugin docs recommend the CLI (HERDR_BIN_PATH) over the raw socket.
// The one exception is Ping, which talks to the socket directly: it is a
// documented `ping` method and the cheapest reliable "is herdr alive?" check.
package herdr

import (
	"bufio"
	"context"
	"encoding/json"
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
}

// CLI implements Client with the herdr executable.
type CLI struct {
	Bin string // "" = resolve with config.HerdrBin at call time
}

func (c CLI) run(ctx context.Context, args ...string) error {
	bin := c.Bin
	if bin == "" {
		bin = config.HerdrBin()
	}
	if bin == "" {
		return fmt.Errorf("herdr not found (HERDR_BIN_PATH unset and not in PATH)")
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin, args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("herdr %s: %w: %s", strings.Join(args[:min(2, len(args))], " "), err, strings.TrimSpace(string(out)))
	}
	return nil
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
	path := SocketPath()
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

// SocketPath follows herdr's resolution: HERDR_SOCKET_PATH, HERDR_SESSION, default.
func SocketPath() string {
	if p := os.Getenv("HERDR_SOCKET_PATH"); p != "" {
		return p
	}
	home, _ := os.UserHomeDir()
	base := filepath.Join(home, ".config", "herdr")
	if s := os.Getenv("HERDR_SESSION"); s != "" {
		return filepath.Join(base, "sessions", s, "herdr.sock")
	}
	return filepath.Join(base, "herdr.sock")
}
