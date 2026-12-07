package herdr

import (
	"bufio"
	"context"
	"net"
	"os"
	"path/filepath"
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
