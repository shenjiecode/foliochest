package platform

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Rejected inputs must fail before any availability probe or dialog process.
func TestPromptApprovalRejectsInvalidInput(t *testing.T) {
	for _, tc := range []struct {
		name, title, message string
	}{
		{"empty title", "", "synthetic body"},
		{"empty message", "synthetic title", ""},
		{"both empty", "", ""},
		{"NUL in title", "synthetic\x00title", "synthetic body"},
		{"NUL in message", "synthetic title", "synthetic\x00body"},
		{"oversized message", "synthetic title", strings.Repeat("x", 8193)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			decision, err := PromptApproval(context.Background(), tc.title, tc.message)
			if decision != ApprovalDenied || err == nil {
				t.Fatalf("decision=%d err=%v", decision, err)
			}
			if errors.Is(err, ErrApprovalUnavailable) {
				t.Fatal("input validation must not be reported as unavailability")
			}
			if vErr := validateApprovalText(tc.title, tc.message); vErr == nil {
				t.Fatalf("%s passed validation", tc.name)
			}
		})
	}
}

// Boundary sizes stay valid input; checked directly so no test process ever
// reaches a real dialog even on a developer desktop with DISPLAY set.
func TestApprovalValidationBoundaries(t *testing.T) {
	if err := validateApprovalText("synthetic", strings.Repeat("x", 8192)); err != nil {
		t.Fatal(err)
	}
	if err := validateApprovalText("synthetic", strings.Repeat("x", 8193)); err == nil {
		t.Fatal("oversized message accepted")
	}
	if err := validateApprovalText("synthetic", "包含\n换行"); err != nil {
		t.Fatal(err)
	}
}

func TestPromptApprovalCancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	decision, err := PromptApproval(ctx, "synthetic", "synthetic body")
	if decision != ApprovalDenied || !errors.Is(err, context.Canceled) {
		t.Fatalf("decision=%d err=%v", decision, err)
	}
}

// The bundle icon lookup must only fire inside a real .app layout, and only
// for an existing regular file, so zenity never receives a missing icon path.
func TestBundleIconOnlyInsideAppBundle(t *testing.T) {
	if bundleIcon("") != "" {
		t.Fatal("empty executable accepted")
	}
	root := t.TempDir()
	exe := filepath.Join(root, "FolioChest.app", "Contents", "MacOS", "foliochest")
	if err := os.MkdirAll(filepath.Dir(exe), 0700); err != nil {
		t.Fatal(err)
	}
	resources := filepath.Join(root, "FolioChest.app", "Contents", "Resources")
	icon := filepath.Join(resources, "foliochest.icns")
	if bundleIcon(exe) != "" {
		t.Fatal("missing icon accepted")
	}
	if err := os.MkdirAll(resources, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(icon, []byte("synthetic icon"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := bundleIcon(exe); got != icon {
		t.Fatalf("icon %q", got)
	}
	if err := os.Remove(icon); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(icon, 0700); err == nil {
		if bundleIcon(exe) != "" {
			t.Fatal("directory icon accepted")
		}
	}
}
