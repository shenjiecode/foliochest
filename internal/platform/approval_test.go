package platform

import (
	"context"
	"errors"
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
