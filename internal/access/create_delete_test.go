package access

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/shenjiecode/keyfolio/internal/vault"
)

func TestCreateDraftAndDeleteApproval(t *testing.T) {
	v := vault.New(t.TempDir())
	if err := v.Init("correct-horse-battery"); err != nil {
		t.Fatal(err)
	}
	svc := New(v, "https://vault.example.com")

	// AI proposes creating a new entry in a brand-new group.
	res, err := svc.Create("c1", "Gemini", []vault.CreateEntry{{
		Key:         "cloud/prod-db",
		Description: "Production database notes",
		Group:       "运维",
		Value:       "postgres://secret",
		Format:      "markdown",
	}})
	if err != nil {
		t.Fatalf("Create failed: %v", err)
	}
	if res.State != "pending" || res.RequestID == "" {
		t.Fatalf("expected pending create draft, got %+v", res)
	}
	pending := svc.Pending()
	if len(pending) != 1 || pending[0].Operation != "create" || len(pending[0].NewGroups) != 1 || pending[0].NewGroups[0] != "运维" {
		t.Fatalf("unexpected pending draft: %+v", pending)
	}
	// Draft must NOT be in the vault before approval.
	if _, err := v.Get("cloud/prod-db"); !errors.Is(err, vault.ErrNotFound) {
		t.Fatalf("draft should not exist before approval, got err=%v", err)
	}

	// Test WaitForDecision instant wake-up.
	waitDone := make(chan string, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		st, _ := svc.WaitForDecision(ctx, "c1", res.RequestID)
		waitDone <- st
	}()
	time.Sleep(20 * time.Millisecond)
	if err := svc.Decide(res.RequestID, true); err != nil {
		t.Fatalf("Decide approve create failed: %v", err)
	}
	if st := <-waitDone; st != "complete" {
		t.Fatalf("WaitForDecision returned %q, want complete", st)
	}

	out, err := svc.Result("c1", res.RequestID)
	if err != nil || out.State != "complete" || len(out.Changes) != 1 {
		t.Fatalf("Result after create approval failed: %+v, err=%v", out, err)
	}
	entry, err := v.Get("cloud/prod-db")
	if err != nil {
		t.Fatalf("Get created entry failed: %v", err)
	}
	if entry.ReadPolicy != vault.Ask || entry.WritePolicy != vault.Ask {
		t.Fatalf("created entry policies must default to ask/ask, got %s/%s", entry.ReadPolicy, entry.WritePolicy)
	}
	if entry.Group != "运维" || entry.Format != "markdown" || entry.Value != "postgres://secret" {
		t.Fatalf("unexpected created entry content: %+v", entry)
	}

	// Duplicate key create must fail immediately.
	if _, err := svc.Create("c1", "Gemini", []vault.CreateEntry{{
		Key:         "cloud/prod-db",
		Description: "dup",
		Value:       "x",
	}}); err == nil {
		t.Fatal("expected duplicate key create to fail")
	}

	// Now test AI delete request (must always require approval even if write_policy is allow).
	allow := vault.Allow
	if _, err := v.Commit([]vault.Change{{
		Key:              "cloud/prod-db",
		ExpectedRevision: entry.Revision,
		WritePolicy:      &allow,
	}}, true, true); err != nil {
		t.Fatal(err)
	}
	updated, err := v.Get("cloud/prod-db")
	if err != nil {
		t.Fatal(err)
	}

	// Stale revision must be rejected.
	if _, err := svc.Delete("c1", "Gemini", []vault.DeleteRequest{{
		Key:              "cloud/prod-db",
		ExpectedRevision: entry.Revision,
	}}); !errors.Is(err, vault.ErrConflict) {
		t.Fatalf("expected conflict on stale revision, got %v", err)
	}

	// Matching revision enqueues approval.
	delRes, err := svc.Delete("c1", "Gemini", []vault.DeleteRequest{{
		Key:              "cloud/prod-db",
		ExpectedRevision: updated.Revision,
	}})
	if err != nil || delRes.State != "pending" {
		t.Fatalf("expected pending delete, got %+v err=%v", delRes, err)
	}
	if err := svc.Decide(delRes.RequestID, true); err != nil {
		t.Fatalf("Decide delete failed: %v", err)
	}
	delOut, err := svc.Result("c1", delRes.RequestID)
	if err != nil || delOut.State != "complete" || len(delOut.Changes) != 1 || !delOut.Changes[0].Deleted {
		t.Fatalf("unexpected delete result: %+v err=%v", delOut, err)
	}
	// Entry is now in trash, not active, and cannot be silently recreated by AI.
	if _, err := v.Get("cloud/prod-db"); !errors.Is(err, vault.ErrDeleted) {
		t.Fatalf("expected ErrDeleted, got %v", err)
	}
	if _, err := svc.Create("c1", "Gemini", []vault.CreateEntry{{
		Key:         "cloud/prod-db",
		Description: "recreate",
		Value:       "x",
	}}); err == nil {
		t.Fatal("expected create colliding with trash key to fail")
	}

	// Denied write_policy blocks delete request immediately.
	desc, val := "protected", "secret"
	deny := vault.Deny
	if _, err := v.Commit([]vault.Change{{
		Key:         "protected/key",
		Description: &desc,
		Value:       &val,
		WritePolicy: &deny,
	}}, true, true); err != nil {
		t.Fatal(err)
	}
	prot, err := v.Get("protected/key")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Delete("c1", "Gemini", []vault.DeleteRequest{{
		Key:              "protected/key",
		ExpectedRevision: prot.Revision,
	}}); !errors.Is(err, vault.ErrDenied) {
		t.Fatalf("expected ErrDenied for deny write_policy, got %v", err)
	}
}
