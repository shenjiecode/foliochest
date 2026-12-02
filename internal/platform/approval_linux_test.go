//go:build linux

package platform

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The real library is exercised against a fake dialog helper in a private PATH
// with isolated HOME/XDG/D-Bus. Never open a desktop dialog or inspect the
// developer's actual home; zenity caches its PATH lookup per process, so every
// dialog test runs in a dedicated subprocess. Helper scripts must stick to
// shell builtins: the private PATH intentionally hides coreutils, and it must
// never expose a real qarma/zenity/matedialog.
func TestNativeApprovalHelperIsolated(t *testing.T) {
	root := t.TempDir()
	bin, home := filepath.Join(root, "bin"), filepath.Join(root, "home")
	for _, p := range []string{bin, home} {
		if err := os.Mkdir(p, 0700); err != nil {
			t.Fatal(err)
		}
	}
	// Exit 0 → user pressed 批准; exit 1 → 拒绝/closed window/Esc.
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > \"$FOLIOCHEST_TEST_ARGS\"\nif [ \"$FOLIOCHEST_TEST_MODE\" = deny ]; then exit 1; fi\nexit 0\n"
	if err := os.WriteFile(filepath.Join(bin, "zenity"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"grant", "deny"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			argsFile := filepath.Join(root, "args-"+mode)
			cmd := isolatedHelper(ctx, root, bin, home, "FOLIOCHEST_APPROVAL_HELPER_TEST=1")
			cmd.Env = append(cmd.Env, "FOLIOCHEST_TEST_ARGS="+argsFile, "FOLIOCHEST_TEST_MODE="+mode)
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("%s: %v %s", mode, err, out)
			}
			raw, err := os.ReadFile(argsFile)
			if err != nil {
				t.Fatal(err)
			}
			for _, expected := range []string{
				"--question\n",
				"--title\n资料匣 · 读取授权\n",
				"--text\nAI 请求读取演示条目\n",
				"--ok-label\n批准\n",
				"--cancel-label\n拒绝\n",
				"--default-cancel\n",
				"--icon-name=dialog-password\n",
				"--no-markup\n",
			} {
				if !strings.Contains(string(raw), expected) {
					t.Fatalf("missing arg %q in %q", expected, raw)
				}
			}
			// Width is a Linux-only option in zenity v0.10.15 (the Windows
			// MessageBox backend ignores it), so it is intentionally not sent.
			if strings.Contains(string(raw), "--width") {
				t.Fatalf("unexpected --width arg in %q", raw)
			}
		})
	}
	t.Run("installed app icon", func(t *testing.T) {
		iconDir := filepath.Join(root, "icons", "hicolor", "256x256", "apps")
		if err := os.MkdirAll(iconDir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(iconDir, "foliochest.png"), []byte("synthetic"), 0600); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		argsFile := filepath.Join(root, "args-app-icon")
		cmd := isolatedHelper(ctx, root, bin, home, "FOLIOCHEST_APPROVAL_HELPER_TEST=1")
		cmd.Env = append(cmd.Env, "FOLIOCHEST_TEST_ARGS="+argsFile, "FOLIOCHEST_TEST_MODE=grant")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("app icon: %v %s", err, out)
		}
		raw, err := os.ReadFile(argsFile)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(raw), "--icon-name\nfoliochest\n") {
			t.Fatalf("expected installed foliochest icon, got %q", raw)
		}
	})
}

func TestNativeApprovalContextKillsDialog(t *testing.T) {
	root := t.TempDir()
	bin, home := filepath.Join(root, "bin"), filepath.Join(root, "home")
	for _, p := range []string{bin, home} {
		if err := os.Mkdir(p, 0700); err != nil {
			t.Fatal(err)
		}
	}
	// A dialog that stays open far longer than the helper's own 1.5s timeout,
	// built from shell builtins only (the private PATH hides coreutils).
	script := "#!/bin/sh\nwhile :; do :; done\n"
	if err := os.WriteFile(filepath.Join(bin, "zenity"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := isolatedHelper(ctx, root, bin, home, "FOLIOCHEST_APPROVAL_CANCEL_HELPER_TEST=1")
	start := time.Now()
	// The helper asserts decision=denied + DeadlineExceeded itself; a Fatalf
	// there exits non-zero, which surfaces here.
	out, err := cmd.CombinedOutput()
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("helper did not exit cleanly: %v %s", err, out)
	}
	// The fake dialog never returns on its own; cancellation must have killed
	// it well before the helper could block for the full 30s test budget.
	if elapsed > 10*time.Second {
		t.Fatalf("cancelled dialog not killed promptly: %s", elapsed)
	}
}

func TestNativeApprovalUnavailableHeadless(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	if err := os.Mkdir(home, 0700); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name           string
		display, extra string
	}{
		// No display server at all: fail before probing for a dialog helper.
		{"no display", "", "FOLIOCHEST_APPROVAL_HEADLESS_TEST=1"},
		// A display exists but no zenity/qarma/matedialog on PATH.
		{"no dialog helper", ":synthetic", "FOLIOCHEST_APPROVAL_NODIALOG_TEST=1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			cmd := isolatedHelper(ctx, root, filepath.Join(root, "empty-bin"), home, tc.extra)
			cmd.Env = append(cmd.Env, "DISPLAY="+tc.display)
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("%s: %v %s", tc.name, err, out)
			}
			if !strings.Contains(string(out), "passed") || strings.Contains(string(out), "FAIL") {
				t.Fatalf("unexpected output %q", out)
			}
		})
	}
}

func isolatedHelper(ctx context.Context, root, bin, home, marker string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.v", "-test.run=^TestNativeApprovalHelperProcess$")
	cmd.Env = []string{
		"PATH=" + bin,
		"HOME=" + home,
		"XDG_CONFIG_HOME=" + root,
		"XDG_DATA_HOME=" + root,
		"XDG_DATA_DIRS=" + filepath.Join(root, "xdg-data"),
		"XDG_CACHE_HOME=" + root,
		"XDG_RUNTIME_DIR=" + root,
		"DBUS_SESSION_BUS_ADDRESS=unix:path=" + filepath.Join(root, "no-bus"),
		"DISPLAY=:synthetic",
		"WAYLAND_DISPLAY=",
		marker,
	}
	cmd.Dir = root
	return cmd
}

func TestNativeApprovalHelperProcess(t *testing.T) {
	switch {
	case os.Getenv("FOLIOCHEST_APPROVAL_HELPER_TEST") == "1":
		decision, err := PromptApproval(context.Background(), "资料匣 · 读取授权", "AI 请求读取演示条目")
		granted := os.Getenv("FOLIOCHEST_TEST_MODE") != "deny"
		if granted && (decision != ApprovalGranted || err != nil) {
			t.Fatalf("decision=%d err=%v", decision, err)
		}
		if !granted && (decision != ApprovalDenied || err != nil) {
			t.Fatalf("deny must be a clean decision, got decision=%d err=%v", decision, err)
		}
	case os.Getenv("FOLIOCHEST_APPROVAL_CANCEL_HELPER_TEST") == "1":
		// The parent asserts the helper exits well before the test budget.
		ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
		defer cancel()
		start := time.Now()
		decision, err := PromptApproval(ctx, "synthetic", "synthetic body")
		elapsed := time.Since(start)
		if decision != ApprovalDenied || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("decision=%d err=%v", decision, err)
		}
		if elapsed > 10*time.Second {
			t.Fatalf("dialog survived cancellation: %s", elapsed)
		}
	case os.Getenv("FOLIOCHEST_APPROVAL_HEADLESS_TEST") == "1",
		os.Getenv("FOLIOCHEST_APPROVAL_NODIALOG_TEST") == "1":
		decision, err := PromptApproval(context.Background(), "synthetic", "synthetic body")
		if decision != ApprovalDenied || !errors.Is(err, ErrApprovalUnavailable) {
			t.Fatalf("decision=%d err=%v", decision, err)
		}
	default:
		return
	}
	t.Log("passed")
}
