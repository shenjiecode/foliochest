package server

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/shenjiecode/keyfolio/internal/access"
	"github.com/shenjiecode/keyfolio/internal/platform"
	"github.com/shenjiecode/keyfolio/internal/vault"
)

// popupRecorder stands in for a real system dialog. It never opens a window:
// promptNativeApproval receives a synthetic context that the test controls,
// mirroring a dialog that stays open until the user (or a watchdog) closes it.
type popupRecorder struct {
	mu     sync.Mutex
	calls  int
	titles []string
	bodies []string
	grant  bool
	// open receives the dialog context each time the popup opens.
	open chan context.Context
	// release is closed once to let open dialogs return their decision.
	release chan struct{}
}

func newPopupRecorder(grant bool) *popupRecorder {
	return &popupRecorder{grant: grant, open: make(chan context.Context, 16), release: make(chan struct{})}
}

func (p *popupRecorder) prompt(dialog context.Context, title, body string) (platform.ApprovalDecision, error) {
	p.mu.Lock()
	p.calls++
	p.titles = append(p.titles, title)
	p.bodies = append(p.bodies, body)
	p.mu.Unlock()
	select {
	case p.open <- dialog:
	case <-dialog.Done():
		return platform.ApprovalDenied, dialog.Err()
	}
	select {
	case <-p.release:
		if p.grant {
			return platform.ApprovalGranted, nil
		}
		return platform.ApprovalDenied, nil
	case <-dialog.Done():
		// Closed by the watchdog (webpage decision, lock) — never a grant.
		return platform.ApprovalDenied, dialog.Err()
	}
}

func (p *popupRecorder) count() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls
}

func (p *popupRecorder) last() (string, string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.titles[len(p.titles)-1], p.bodies[len(p.bodies)-1]
}

// installInstantPopup returns a promptApproval that grants or denies without
// blocking, like a user answering immediately.
func installInstantPopup(b *testBrowser, grant bool) *int {
	calls := 0
	b.app.promptApproval = func(context.Context, string, string) (platform.ApprovalDecision, error) {
		calls++
		if grant {
			return platform.ApprovalGranted, nil
		}
		return platform.ApprovalDenied, nil
	}
	return &calls
}

// installRecordingPopup answers immediately while recording every title/body,
// like a user who reads the popup and answers at once.
func installRecordingPopup(b *testBrowser, grant bool) *popupRecorder {
	rec := newPopupRecorder(grant)
	close(rec.release)
	b.app.promptApproval = rec.prompt
	return rec
}

func nativeStdioSession(t *testing.T, b *testBrowser, protocol string, options *mcp.ClientOptions) *mcp.ClientSession {
	t.Helper()
	if protocol == "2026-07-28" {
		return modernSession(t, b, "stdio", options, "native")
	}
	return approvalStdioSession(t, b, protocol, options, "native")
}

func askReadEntry(t *testing.T, b *testBrowser, key string) vault.Summary {
	t.Helper()
	ask := vault.Ask
	description, value := "synthetic notes", "SYNTHETIC_PRIVATE_VALUE"
	attachments := []vault.Attachment{
		{Name: "a.txt", MediaType: "text/plain", Data: []byte("SYNTHETIC_ATTACHMENT_A")},
		{Name: "b.pdf", MediaType: "application/pdf", Data: []byte("SYNTHETIC_ATTACHMENT_B")},
	}
	rows, err := b.app.Vault.Commit([]vault.Change{{Key: key, Description: &description, Value: &value, ReadPolicy: &ask, Attachments: &attachments}}, true, true)
	if err != nil {
		t.Fatal(err)
	}
	return rows[0]
}

func askWriteEntry(t *testing.T, b *testBrowser, key string) vault.Summary {
	t.Helper()
	ask := vault.Ask
	description, value := "synthetic notes", "SYNTHETIC_PRIVATE_VALUE"
	rows, err := b.app.Vault.Commit([]vault.Change{{Key: key, Description: &description, Value: &value, WritePolicy: &ask}}, true, true)
	if err != nil {
		t.Fatal(err)
	}
	return rows[0]
}

func TestNativeReadApprovedViaPopup(t *testing.T) {
	for _, transport := range []string{"stdio", "http"} {
		t.Run(transport, func(t *testing.T) {
			b := setupHTTP(t)
			b.seed()
			askReadEntry(t, b, "demo/ask")
			prompts := installInstantPopup(b, true)
			if transport == "http" {
				enableTestHTTP(b)
			}
			session := modernSession(t, b, transport, nil, "native")
			result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "read_entries", Arguments: readArgs{Entries: []vault.ReadSpec{{Key: "demo/ask", IncludeValue: true}}}})
			if err != nil {
				t.Fatal(err)
			}
			out := toolOutput[access.Result](t, result)
			// The popup answered inside the same tool call: no second round trip.
			if out.State != "complete" || len(out.Reads) != 1 || *out.Reads[0].Value != "SYNTHETIC_PRIVATE_VALUE" {
				t.Fatalf("state=%s reads=%d", out.State, len(out.Reads))
			}
			if *prompts != 1 {
				t.Fatalf("popup invoked %d times", *prompts)
			}
			if pending := b.app.Access.Pending(); len(pending) != 0 {
				t.Fatalf("approved request still pending: %d", len(pending))
			}
		})
	}
}

func TestNativeReadDeniedViaPopup(t *testing.T) {
	b := setupHTTP(t)
	b.seed()
	askReadEntry(t, b, "demo/ask")
	prompts := installInstantPopup(b, false)
	session := nativeStdioSession(t, b, "2026-07-28", nil)
	result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "read_entries", Arguments: readArgs{Entries: []vault.ReadSpec{{Key: "demo/ask", IncludeValue: true}}}})
	if err != nil {
		t.Fatal(err)
	}
	out := toolOutput[access.Result](t, result)
	if out.State != "denied" || len(out.Reads) != 0 {
		t.Fatalf("state=%s reads=%d", out.State, len(out.Reads))
	}
	if *prompts != 1 {
		t.Fatalf("popup invoked %d times", *prompts)
	}
	// A popup denial is final: no second dialog, no lingering pending request.
	if pending := b.app.Access.Pending(); len(pending) != 0 {
		t.Fatalf("denied request still pending: %d", len(pending))
	}
}

func TestNativeReplaceApprovedViaPopup(t *testing.T) {
	b := setupHTTP(t)
	original := askWriteEntry(t, b, "demo/write")
	prompts := installInstantPopup(b, true)
	session := nativeStdioSession(t, b, "2026-07-28", nil)
	replacement := "SYNTHETIC_REPLACEMENT"
	result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "replace_entries", Arguments: replaceArgs{Changes: []replaceChange{{Key: original.Key, ExpectedRevision: original.Revision, Value: &replacement}}}})
	if err != nil {
		t.Fatal(err)
	}
	out := toolOutput[access.Result](t, result)
	if out.State != "complete" || len(out.Changes) != 1 || out.Changes[0].Revision == original.Revision {
		t.Fatalf("state=%s changes=%d", out.State, len(out.Changes))
	}
	if *prompts != 1 {
		t.Fatalf("popup invoked %d times", *prompts)
	}
	entry, err := b.app.Vault.Get(original.Key)
	if err != nil || entry.Value != replacement {
		t.Fatalf("vault not updated: %v", err)
	}
	// The replaced value stays recoverable from the entry history.
	history, err := b.app.Vault.History(original.Key)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, v := range history.Versions {
		if v.Revision == original.Revision && v.Available {
			found = true
		}
	}
	if !found {
		t.Fatal("old revision missing from history")
	}
}

func TestNativeReplaceDeniedViaPopup(t *testing.T) {
	b := setupHTTP(t)
	original := askWriteEntry(t, b, "demo/write")
	prompts := installInstantPopup(b, false)
	session := nativeStdioSession(t, b, "2026-07-28", nil)
	replacement := "SYNTHETIC_REPLACEMENT"
	result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "replace_entries", Arguments: replaceArgs{Changes: []replaceChange{{Key: original.Key, ExpectedRevision: original.Revision, Value: &replacement}}}})
	if err != nil {
		t.Fatal(err)
	}
	out := toolOutput[access.Result](t, result)
	if out.State != "denied" {
		t.Fatalf("state=%s", out.State)
	}
	if *prompts != 1 {
		t.Fatalf("popup invoked %d times", *prompts)
	}
	entry, err := b.app.Vault.Get(original.Key)
	if err != nil || entry.Value != "SYNTHETIC_PRIVATE_VALUE" || entry.Revision != original.Revision {
		t.Fatalf("denied replacement modified the vault: %v", err)
	}
	if pending := b.app.Access.Pending(); len(pending) != 0 {
		t.Fatalf("denied request still pending: %d", len(pending))
	}
}

func TestNativePopupPromptContent(t *testing.T) {
	b := setupHTTP(t)
	askReadEntry(t, b, "demo/ask")
	askWriteEntry(t, b, "demo/write")
	session := nativeStdioSession(t, b, "2026-07-28", nil)
	if result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "read_entries", Arguments: readArgs{Entries: []vault.ReadSpec{
		{Key: "demo/ask", IncludeValue: true},
		{Key: "demo/ask\nforged", IncludeValue: false, AllAttachments: true},
	}}}); err == nil && !result.IsError {
		t.Fatal("read with unknown key must fail")
	}
	// Craft a readable pending read instead: single ask entry. Attachment data
	// itself is not returned over MCP (the SDK output schema rejects base64
	// strings), so the wire-level read stays value-only.
	recorder := installRecordingPopup(b, true)
	result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "read_entries", Arguments: readArgs{Entries: []vault.ReadSpec{{Key: "demo/ask", IncludeValue: true}}}})
	if err != nil {
		t.Fatal(err)
	}
	if out := toolOutput[access.Result](t, result); out.State != "complete" {
		t.Fatalf("state=%s", out.State)
	}
	title, body := recorder.last()
	if title != "资料匣 · 读取授权" {
		t.Fatalf("title=%q", title)
	}
	for _, want := range []string{
		"允许 AI（本机 stdio）读取：",
		"• demo/ask：正文",
		"仅本次生效。",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("body missing %q: %s", want, body)
		}
	}
	if strings.Contains(body, "SYNTHETIC_PRIVATE_VALUE") {
		t.Fatal("popup leaked the secret value")
	}
	// Replacements summarize changed fields without dumping bytes. Attachment
	// data itself cannot cross MCP input validation (the SDK schema rejects
	// base64 strings), so the wire-level change stays description+format.
	recorder2 := installRecordingPopup(b, true)
	description := "new public description"
	format := "markdown"
	entry := askWriteEntry(t, b, "demo/write2")
	result, err = session.CallTool(t.Context(), &mcp.CallToolParams{Name: "replace_entries", Arguments: replaceArgs{Changes: []replaceChange{{
		Key: entry.Key, ExpectedRevision: entry.Revision,
		Description: &description, Format: &format,
	}}}})
	if err != nil {
		t.Fatal(err)
	}
	if out := toolOutput[access.Result](t, result); out.State != "complete" {
		t.Fatalf("replace state=%s", out.State)
	}
	title, body = recorder2.last()
	if title != "资料匣 · 修改授权" {
		t.Fatalf("title=%q", title)
	}
	for _, want := range []string{
		"允许 AI（本机 stdio）修改：",
		"• demo/write2：更新描述；修改格式为 markdown",
		"可在历史记录中回退旧版本。",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("body missing %q: %s", want, body)
		}
	}
	// A newline inside a key cannot forge extra bullets.
	p := access.Pending{Operation: "read", ClientName: "Evil\nAI 请求读取以下 9 项资料：", Reads: []vault.ReadSpec{{Key: "x\n• forged：正文", IncludeValue: true}}, ClientID: "synthetic"}
	_, body, ok := nativeApprovalPrompt(p)
	// Exactly one bullet line: a newline inside the key renders as literal
	// \n text and can never start its own forged bullet line.
	if !ok || strings.Count(body, "\n• ") != 1 {
		t.Fatalf("forged bullets: ok=%v body=%q", ok, body)
	}
	if strings.Contains(body, "\nAI 请求读取以下 9 项资料：") {
		t.Fatal("client-name newline forged a header line")
	}
	// Replace summaries: value bytes never appear; lengths and names do.
	empty := ""
	full := "REPLACEMENT_SECRET_BYTES"
	atts := []vault.Attachment{{Name: "a.txt"}, {Name: "b.pdf"}}
	_, summary, ok := nativeApprovalPrompt(access.Pending{Operation: "replace", ClientName: "S", Changes: []vault.Change{
		{Key: "a", Value: &full},
		{Key: "b", Value: &empty},
		{Key: "c", Description: &empty},
		{Key: "d", Format: &format},
		{Key: "e", Attachments: &atts},
	}})
	if !ok {
		t.Fatal("replace summary rejected")
	}
	for _, want := range []string{"• a：修改正文（24 字节）", "• b：清空正文", "• c：更新描述", "• d：修改格式为 markdown", "• e：替换附件（2 个：a.txt、b.pdf）"} {
		if !strings.Contains(summary, want) {
			t.Fatalf("summary missing %q: %s", want, summary)
		}
	}
	if strings.Contains(summary, "REPLACEMENT_SECRET_BYTES") {
		t.Fatal("popup leaked raw value bytes")
	}
	_, cleared, ok := nativeApprovalPrompt(access.Pending{Operation: "replace", ClientName: "S", Changes: []vault.Change{{Key: "f", Attachments: &[]vault.Attachment{}}}})
	if !ok || !strings.Contains(cleared, "• f：清空附件") {
		t.Fatalf("cleared attachments summary: ok=%v %s", ok, cleared)
	}
	// Scope formatting: every requested key and attachment stays visible.
	_, scopes, _ := nativeApprovalPrompt(access.Pending{Operation: "read", ClientName: "S", Reads: []vault.ReadSpec{
		{Key: "a", IncludeValue: true, Attachments: []string{"a.txt", "b.pdf"}},
		{Key: "b", IncludeValue: false, AllAttachments: true},
		{Key: "c", IncludeValue: false, Attachments: []string{"only.txt"}},
	}})
	for _, want := range []string{"• a：正文；附件 a.txt、b.pdf", "• b：仅全部附件", "• c：仅附件 only.txt"} {
		if !strings.Contains(scopes, want) {
			t.Fatalf("scope missing %q: %s", want, scopes)
		}
	}
}

func TestNativeUnavailablePopupFallsBackToWebpage(t *testing.T) {
	for _, transport := range []string{"stdio", "http"} {
		t.Run(transport, func(t *testing.T) {
			b := setupHTTP(t) // promptApproval stays the unavailable stub
			b.seed()
			askReadEntry(t, b, "demo/ask")
			if transport == "http" {
				enableTestHTTP(b)
			}
			session := modernSession(t, b, transport, nil, "native")
			result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "read_entries", Arguments: readArgs{Entries: []vault.ReadSpec{{Key: "demo/ask", IncludeValue: true}}}})
			if err != nil {
				t.Fatal(err)
			}
			out := toolOutput[access.Result](t, result)
			// No implicit denial: the request stays pending for the webpage.
			if out.State != "pending" || !strings.Contains(out.Message, "系统弹窗不可用") || !strings.Contains(out.ApprovalURL, "/#approvals") {
				t.Fatalf("state=%s message=%q url=%q", out.State, out.Message, out.ApprovalURL)
			}
			pending := b.app.Access.Pending()
			if len(pending) != 1 || pending[0].ID != out.RequestID {
				t.Fatalf("pending queue mismatch: %d", len(pending))
			}
			if err := b.app.Access.Decide(pending[0].ID, true); err != nil {
				t.Fatal(err)
			}
			result, err = session.CallTool(t.Context(), &mcp.CallToolParams{Name: "request_result", Arguments: resultArgs{RequestID: out.RequestID}})
			if err != nil {
				t.Fatal(err)
			}
			done := toolOutput[access.Result](t, result)
			if done.State != "complete" || len(done.Reads) != 1 || *done.Reads[0].Value != "SYNTHETIC_PRIVATE_VALUE" {
				t.Fatalf("state=%s reads=%d", done.State, len(done.Reads))
			}
		})
	}
}

func TestNativeOversizedPromptFallsBackToWebpage(t *testing.T) {
	b := setupHTTP(t)
	askReadEntry(t, b, "demo/ask")
	askReadEntry(t, b, "demo/ask2")
	prompts := installInstantPopup(b, true)
	session := nativeStdioSession(t, b, "2026-07-28", nil)
	// Two entries × sixteen 200-byte attachment names push the popup body well past 4000 bytes.
	attachments := make([]string, 16)
	for i := range attachments {
		attachments[i] = strings.Repeat("n", 200)
	}
	result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "read_entries", Arguments: readArgs{Entries: []vault.ReadSpec{
		{Key: "demo/ask", IncludeValue: true, Attachments: attachments},
		{Key: "demo/ask2", IncludeValue: true, Attachments: attachments},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	out := toolOutput[access.Result](t, result)
	if out.State != "pending" || !strings.Contains(out.Message, "系统弹窗") {
		t.Fatalf("state=%s message=%q", out.State, out.Message)
	}
	if *prompts != 0 {
		t.Fatalf("popup opened for oversized prompt (%d times)", *prompts)
	}
	if len(b.app.Access.Pending()) != 1 {
		t.Fatal("request not left pending for the webpage")
	}
}

// Native prompt builders reject oversized or unsuitable bodies directly.
func TestNativeApprovalPromptBounds(t *testing.T) {
	long := make([]vault.ReadSpec, 20)
	for i := range long {
		long[i] = vault.ReadSpec{Key: strings.Repeat("k", 240), IncludeValue: true, Attachments: []string{strings.Repeat("n", 240)}}
	}
	if _, body, ok := nativeApprovalPrompt(access.Pending{Operation: "read", ClientName: "S", Reads: long}); ok || body != "" {
		t.Fatal("oversized native prompt approved")
	}
	if _, _, ok := nativeApprovalPrompt(access.Pending{Operation: "read", Reads: nil}); ok {
		t.Fatal("empty read list approved")
	}
	if _, _, ok := nativeApprovalPrompt(access.Pending{Operation: "replace", Changes: nil}); ok {
		t.Fatal("empty change list approved")
	}
	if _, _, ok := nativeApprovalPrompt(access.Pending{Operation: "unknown"}); ok {
		t.Fatal("unknown operation approved")
	}
}

func TestNativeWebpageDecisionClosesOpenPopup(t *testing.T) {
	for _, grant := range []bool{true, false} {
		t.Run(map[bool]string{true: "webpage-accept", false: "webpage-deny"}[grant], func(t *testing.T) {
			b := setupHTTP(t)
			b.seed()
			askReadEntry(t, b, "demo/ask")
			recorder := newPopupRecorder(true) // late native answer always grants
			b.app.promptApproval = recorder.prompt
			session := nativeStdioSession(t, b, "2026-07-28", nil)
			done := make(chan *mcp.CallToolResult, 1)
			callErr := make(chan error, 1)
			go func() {
				result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "read_entries", Arguments: readArgs{Entries: []vault.ReadSpec{{Key: "demo/ask", IncludeValue: true}}}})
				done <- result
				callErr <- err
			}()
			var dialog context.Context
			select {
			case dialog = <-recorder.open:
			case <-time.After(5 * time.Second):
				t.Fatal("popup never opened")
			}
			pending := b.app.Access.Pending()
			if len(pending) != 1 {
				t.Fatalf("pending queue mismatch: %d", len(pending))
			}
			// The webpage decides while the popup is still open.
			if err := b.app.Access.Decide(pending[0].ID, grant); err != nil {
				t.Fatal(err)
			}
			select {
			case <-dialog.Done():
			case <-time.After(2 * time.Second):
				t.Fatal("webpage decision did not close the popup promptly")
			}
			// A late popup answer must not overwrite the webpage decision.
			close(recorder.release)
			var result *mcp.CallToolResult
			select {
			case result = <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("tool call never returned")
			}
			if err := <-callErr; err != nil {
				t.Fatal(err)
			}
			out := toolOutput[access.Result](t, result)
			want := "denied"
			if grant {
				want = "complete"
			}
			if out.State != want {
				t.Fatalf("state=%s want=%s", out.State, want)
			}
			if recorder.count() != 1 {
				t.Fatalf("popup opened %d times", recorder.count())
			}
			if grant && (len(out.Reads) != 1 || *out.Reads[0].Value != "SYNTHETIC_PRIVATE_VALUE") {
				t.Fatal("webpage-approved read not returned")
			}
			if !grant && len(out.Reads) != 0 {
				t.Fatal("webpage denial leaked content")
			}
		})
	}
}

func TestNativeVaultLockClosesOpenPopup(t *testing.T) {
	b := setupHTTP(t)
	b.seed()
	askReadEntry(t, b, "demo/ask")
	recorder := newPopupRecorder(true)
	b.app.promptApproval = recorder.prompt
	session := nativeStdioSession(t, b, "2026-07-28", nil)
	done := make(chan *mcp.CallToolResult, 1)
	callErr := make(chan error, 1)
	go func() {
		result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "read_entries", Arguments: readArgs{Entries: []vault.ReadSpec{{Key: "demo/ask", IncludeValue: true}}}})
		done <- result
		callErr <- err
	}()
	var dialog context.Context
	select {
	case dialog = <-recorder.open:
	case <-time.After(5 * time.Second):
		t.Fatal("popup never opened")
	}
	b.app.Access.Lock()
	select {
	case <-dialog.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("vault lock did not close the popup promptly")
	}
	// Even a granted popup answer after the lock must not unlock anything.
	close(recorder.release)
	select {
	case result := <-done:
		if err := <-callErr; err == nil && !result.IsError {
			t.Fatal("locked tool call succeeded")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("tool call never returned")
	}
	if !b.app.Vault.Locked() {
		t.Fatal("vault unlocked by late popup grant")
	}
}

func TestNativePopupsStrictlySerialized(t *testing.T) {
	b := setupHTTP(t)
	b.seed()
	askReadEntry(t, b, "demo/ask")
	second := askReadEntry(t, b, "demo/second")
	recorder := newPopupRecorder(true)
	b.app.promptApproval = recorder.prompt
	session := nativeStdioSession(t, b, "2026-07-28", nil)
	read := func(key string) (*mcp.CallToolResult, error) {
		return session.CallTool(t.Context(), &mcp.CallToolParams{Name: "read_entries", Arguments: readArgs{Entries: []vault.ReadSpec{{Key: key, IncludeValue: true}}}})
	}
	firstDone := make(chan struct{})
	var firstResult *mcp.CallToolResult
	var firstErr error
	go func() {
		firstResult, firstErr = read("demo/ask")
		close(firstDone)
	}()
	var firstDialog context.Context
	select {
	case firstDialog = <-recorder.open:
	case <-time.After(5 * time.Second):
		t.Fatal("first popup never opened")
	}
	// The second request must queue while the first dialog is open.
	secondDone := make(chan struct{})
	var secondResult *mcp.CallToolResult
	var secondErr error
	go func() {
		secondResult, secondErr = read(second.Key)
		close(secondDone)
	}()
	select {
	case <-time.After(700 * time.Millisecond):
	case <-recorder.open:
		t.Fatal("second popup opened concurrently")
	case <-secondDone:
		t.Fatal("second request finished while first dialog open")
	}
	if recorder.count() != 1 {
		t.Fatalf("popup opened %d times", recorder.count())
	}
	// While queued, the second request can still be decided on the webpage.
	pending := b.app.Access.Pending()
	if len(pending) != 2 {
		t.Fatalf("pending queue mismatch: %d", len(pending))
	}
	var secondID string
	for _, p := range pending {
		if p.ID != "" && p.Reads[0].Key == second.Key {
			secondID = p.ID
		}
	}
	if secondID == "" {
		t.Fatal("second request not found in pending queue")
	}
	if err := b.app.Access.Decide(secondID, true); err != nil {
		t.Fatal(err)
	}
	select {
	case <-secondDone:
	case <-time.After(5 * time.Second):
		t.Fatal("queued request did not observe the webpage decision")
	}
	secondOut := toolOutput[access.Result](t, secondResult)
	if secondOut.State != "complete" || len(secondOut.Reads) != 1 {
		t.Fatalf("second state=%s", secondOut.State)
	}
	if secondErr != nil {
		t.Fatal(secondErr)
	}
	// The first dialog is still open and untouched by the webpage decision.
	select {
	case <-firstDialog.Done():
		t.Fatal("queued decision cancelled the unrelated open popup")
	default:
	}
	// The first dialog is still open; answering it must not touch the second.
	close(recorder.release)
	select {
	case <-firstDone:
	case <-time.After(5 * time.Second):
		t.Fatal("first tool call never returned")
	}
	if firstErr != nil {
		t.Fatal(firstErr)
	}
	firstOut := toolOutput[access.Result](t, firstResult)
	if firstOut.State != "complete" || len(firstOut.Reads) != 1 {
		t.Fatalf("first state=%s", firstOut.State)
	}
	if recorder.count() != 1 {
		t.Fatalf("second popup opened after queue resolution: %d", recorder.count())
	}
}

// Native mode must never fall back to MCP elicitation, even when the client
// declares full form capability, on both legacy and modern protocol versions.
func TestNativeNeverElicits(t *testing.T) {
	for _, protocol := range []string{"2025-11-25", "2026-07-28"} {
		t.Run(protocol, func(t *testing.T) {
			b := setupHTTP(t)
			b.seed()
			askReadEntry(t, b, "demo/ask")
			prompts := installInstantPopup(b, true)
			elicitations := 0
			options := &mcp.ClientOptions{ElicitationHandler: func(context.Context, *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
				elicitations++
				return &mcp.ElicitResult{Action: "accept", Content: map[string]any{"approve": true}}, nil
			}}
			session := nativeStdioSession(t, b, protocol, options)
			result, err := session.CallTool(t.Context(), syntheticReadFor("demo/ask"))
			if err != nil {
				t.Fatal(err)
			}
			out := toolOutput[access.Result](t, result)
			if out.State != "complete" || len(out.Reads) != 1 || *out.Reads[0].Value != "SYNTHETIC_PRIVATE_VALUE" {
				t.Fatalf("state=%s reads=%d", out.State, len(out.Reads))
			}
			if elicitations != 0 {
				t.Fatalf("elicitation invoked %d times in native mode", elicitations)
			}
			if *prompts != 1 {
				t.Fatalf("popup invoked %d times", *prompts)
			}
		})
	}
}

func syntheticReadFor(key string) *mcp.CallToolParams {
	return &mcp.CallToolParams{Name: "read_entries", Arguments: readArgs{Entries: []vault.ReadSpec{{Key: key, IncludeValue: true}}}}
}
