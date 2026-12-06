package server

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/shenjiecode/keyfolio/internal/access"
)

type approvalBearerTransport struct{ token, approval string }

func (t approvalBearerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	copyReq := req.Clone(req.Context())
	copyReq.Header = req.Header.Clone()
	copyReq.Header.Set("Authorization", "Bearer "+t.token)
	if t.approval != "" {
		copyReq.Header.Set("X-FolioChest-Approval", t.approval)
	}
	return http.DefaultTransport.RoundTrip(copyReq)
}

func TestWebApprovalModeSkipsHarnessElicitation(t *testing.T) {
	b := setupHTTP(t)
	b.seed()
	prompts := 0
	options := &mcp.ClientOptions{ElicitationHandler: func(context.Context, *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
		prompts++
		return &mcp.ElicitResult{Action: "accept", Content: map[string]any{"approve": true}}, nil
	}}
	_, token, err := b.app.clients.Add("synthetic-web-approval")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	client := mcp.NewClient(&mcp.Implementation{Name: "synthetic-web-approval", Version: "1"}, options)
	tr := &mcp.StreamableClientTransport{Endpoint: b.url + "/mcp", HTTPClient: &http.Client{Transport: approvalBearerTransport{token, "web"}}, MaxRetries: -1}
	session, err := client.Connect(ctx, tr, &mcp.ClientSessionOptions{ProtocolVersion: "2026-07-28"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { session.Close() })

	result, err := session.CallTool(t.Context(), syntheticRead())
	if err != nil {
		t.Fatal(err)
	}
	out := toolOutput[access.Result](t, result)
	if prompts != 0 {
		t.Fatalf("elicitation handler invoked %d times", prompts)
	}
	if out.State != "pending" || out.RequestID == "" || out.ApprovalURL == "" {
		t.Fatalf("state=%s request_id=%q approval_url=%q", out.State, out.RequestID, out.ApprovalURL)
	}
	if !strings.Contains(out.Message, "仅网页审批") {
		t.Fatalf("unexpected message: %s", out.Message)
	}
	raw, _ := json.Marshal(result)
	if strings.Contains(string(raw), "SYNTHETIC_PRIVATE_VALUE") {
		t.Fatal("secret leaked in pending result")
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
		t.Fatalf("approved read not returned once: %+v", done)
	}
	replay, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "request_result", Arguments: resultArgs{RequestID: out.RequestID}})
	if err != nil {
		t.Fatal(err)
	}
	again := toolOutput[access.Result](t, replay)
	if len(again.Reads) != 0 {
		t.Fatalf("replayed secret: %+v", again)
	}
}

func TestInvalidApprovalHeaderRejected(t *testing.T) {
	b := setupHTTP(t)
	b.seed()
	_, token, err := b.app.clients.Add("synthetic-bad-approval")
	if err != nil {
		t.Fatal(err)
	}
	httpReq, _ := http.NewRequest("POST", b.url+"/mcp", strings.NewReader("{}"))
	httpReq.Header.Set("Authorization", "Bearer "+token)
	httpReq.Header.Set("X-FolioChest-Approval", "harness")
	res, err := http.DefaultClient.Do(httpReq)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != 400 {
		t.Fatal("HTTP /mcp accepted invalid approval header", res.StatusCode)
	}
	var body struct {
		Error string `json:"error"`
	}
	if err = json.NewDecoder(res.Body).Decode(&body); err != nil || !strings.Contains(body.Error, "无效的审批方式") {
		t.Fatal(body, err)
	}
}
