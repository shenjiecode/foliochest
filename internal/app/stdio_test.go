package app

import (
	"bufio"
	"encoding/json"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/shenjiecode/keyfolio/internal/access"
	"github.com/shenjiecode/keyfolio/internal/fsutil"
)

func TestRunStdioRejectsInvalidApprovalMode(t *testing.T) {
	for _, mode := range []string{"harness", "NATIVE", "auto ", "--native"} {
		err := runStdio([]string{"--approval", mode})
		if err == nil || !strings.Contains(err.Error(), "无效的审批方式，仅支持 native、auto 或 web") {
			t.Fatalf("approval %q: expected approval mode validation failure, got %v", mode, err)
		}
	}
}

// Valid modes must pass validation and fail later at the local dial only,
// proving no real config or socket was touched before the validation gate.
func TestRunStdioAcceptsApprovalModesBeforeDialing(t *testing.T) {
	for _, args := range [][]string{
		{"--approval", "native", "--device-dir", t.TempDir()},
		{"--approval", "auto", "--device-dir", t.TempDir()},
		{"--approval", "web", "--device-dir", t.TempDir()},
		{"--approval=", "--device-dir", t.TempDir()},
		{"--device-dir", t.TempDir()},
	} {
		err := runStdio(args)
		if err == nil || !strings.Contains(err.Error(), "无法连接本机 stdio MCP") {
			t.Fatalf("args %v: expected local dial failure, got %v", args, err)
		}
	}
}

// connectStdio must propagate every non-empty approval mode in
// X-FolioChest-Approval; native, auto and web all reach the bridge unchanged.
func TestConnectStdioPropagatesApprovalMode(t *testing.T) {
	for _, mode := range []string{"native", "auto", "web"} {
		t.Run(mode, func(t *testing.T) {
			device := t.TempDir()
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { listener.Close() })
			headers := make(chan http.Header, 1)
			go func() {
				conn, err := listener.Accept()
				if err != nil {
					return
				}
				defer conn.Close()
				req, err := http.ReadRequest(bufio.NewReader(conn))
				if err != nil {
					return
				}
				headers <- req.Header
				_, _ = conn.Write([]byte("HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: foliochest-stdio\r\n\r\n"))
			}()
			info := instanceInfo{URL: "http://" + listener.Addr().String(), Token: access.ID()}
			raw, _ := json.Marshal(info)
			if err := fsutil.WriteFile(filepath.Join(device, "mcp-stdio.json"), raw); err != nil {
				t.Fatal(err)
			}
			conn, _, err := connectStdio(device, mode)
			if err != nil {
				t.Fatal(err)
			}
			conn.Close()
			select {
			case h := <-headers:
				if got := h.Get("X-FolioChest-Approval"); got != mode {
					t.Fatalf("X-FolioChest-Approval=%q want %q", got, mode)
				}
				if got := h.Get("X-FolioChest-Stdio"); got != info.Token {
					t.Fatalf("token header mismatch: %q", got)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("bridge never received the upgrade request")
			}
		})
	}
}

// An empty mode string must not send a stale or forged header value.
func TestConnectStdioEmptyApprovalOmitsHeader(t *testing.T) {
	device := t.TempDir()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	headers := make(chan http.Header, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		req, err := http.ReadRequest(bufio.NewReader(conn))
		if err != nil {
			return
		}
		headers <- req.Header
		_, _ = conn.Write([]byte("HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: foliochest-stdio\r\n\r\n"))
	}()
	info := instanceInfo{URL: "http://" + listener.Addr().String(), Token: access.ID()}
	raw, _ := json.Marshal(info)
	if err := fsutil.WriteFile(filepath.Join(device, "mcp-stdio.json"), raw); err != nil {
		t.Fatal(err)
	}
	conn, _, err := connectStdio(device, "")
	if err != nil {
		t.Fatal(err)
	}
	conn.Close()
	select {
	case h := <-headers:
		if _, set := h["X-FolioChest-Approval"]; set {
			t.Fatalf("unexpected X-FolioChest-Approval header: %q", h.Get("X-FolioChest-Approval"))
		}
	case <-time.After(5 * time.Second):
		t.Fatal("bridge never received the upgrade request")
	}
}

// Defensive: connectStdio rejects a missing or corrupted instance file.
func TestConnectStdioMissingInstanceFails(t *testing.T) {
	if _, _, err := connectStdio(t.TempDir(), "native"); err == nil || !strings.Contains(err.Error(), "无法连接本机 stdio MCP") {
		t.Fatalf("expected dial failure, got %v", err)
	}
}
