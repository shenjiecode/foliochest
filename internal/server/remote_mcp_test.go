package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/shenjiecode/keyfolio/internal/access"
	"github.com/shenjiecode/keyfolio/internal/notify/feishu"
	"github.com/shenjiecode/keyfolio/internal/vault"
)

func TestRemoteMCPOAuth21FullFlowAndRevoke(t *testing.T) {
	b := setupHTTP(t)
	b.seed()
	// Start locked so we also verify master-password unlock inside /oauth/authorize!
	b.app.Access.Lock()

	// 1. Discovery endpoints
	resp, err := http.Get(b.url + "/.well-known/oauth-protected-resource")
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("protected resource metadata failed: %v %+v", err, resp)
	}
	var prMeta struct {
		Resource             string   `json:"resource"`
		AuthorizationServers []string `json:"authorization_servers"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&prMeta)
	resp.Body.Close()
	if prMeta.Resource != b.url+"/mcp" || len(prMeta.AuthorizationServers) != 1 || prMeta.AuthorizationServers[0] != b.url {
		t.Fatalf("unexpected protected resource metadata: %+v", prMeta)
	}

	resp, err = http.Get(b.url + "/.well-known/oauth-authorization-server")
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("auth server metadata failed: %v %+v", err, resp)
	}
	var asMeta struct {
		Issuer                string `json:"issuer"`
		AuthorizationEndpoint string `json:"authorization_endpoint"`
		TokenEndpoint         string `json:"token_endpoint"`
		RegistrationEndpoint  string `json:"registration_endpoint"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&asMeta)
	resp.Body.Close()
	if asMeta.RegistrationEndpoint != b.url+"/oauth/register" || asMeta.TokenEndpoint != b.url+"/oauth/token" {
		t.Fatalf("unexpected auth server metadata: %+v", asMeta)
	}

	// 2. Dynamic Client Registration (DCR)
	regBody, _ := json.Marshal(map[string]any{
		"client_name":                "Gemini Web",
		"redirect_uris":              []string{"https://gemini.google.com/oauth/callback"},
		"token_endpoint_auth_method": "none",
	})
	resp, err = http.Post(asMeta.RegistrationEndpoint, "application/json", bytes.NewReader(regBody))
	if err != nil || resp.StatusCode != http.StatusCreated {
		t.Fatalf("DCR failed: %v %+v", err, resp)
	}
	var reg struct {
		ClientID string `json:"client_id"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&reg)
	resp.Body.Close()
	if reg.ClientID == "" {
		t.Fatal("empty client_id from DCR")
	}

	// 3. PKCE challenge & /oauth/authorize GET + POST
	verifier := "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])

	jar, _ := cookiejar.New(nil)
	noRedirect := &http.Client{
		Jar: jar,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	authURL := asMeta.AuthorizationEndpoint + "?" + url.Values{
		"response_type":         {"code"},
		"client_id":             {reg.ClientID},
		"redirect_uri":          {"https://gemini.google.com/oauth/callback"},
		"code_challenge":        {challenge},
		"code_challenge_method": {"S256"},
		"state":                 {"st-999"},
		"scope":                 {"mcp"},
	}.Encode()
	resp, err = noRedirect.Get(authURL)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("GET authorize failed: %v %+v", err, resp)
	}
	if got := resp.Header.Get("Referrer-Policy"); got != "same-origin" {
		t.Fatalf("expected Referrer-Policy same-origin, got %q", got)
	}
	if csp := resp.Header.Get("Content-Security-Policy"); strings.Contains(csp, "form-action") || !strings.Contains(csp, "script-src 'none'") {
		t.Fatalf("unexpected OAuth authorize CSP: %q", csp)
	}
	htmlBytes, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	m := regexp.MustCompile(`name="csrf" value="([^"]+)"`).FindSubmatch(htmlBytes)
	if len(m) != 2 {
		t.Fatalf("missing csrf token in authorize page: %s", string(htmlBytes))
	}
	csrf := string(m[1])

	form := url.Values{
		"csrf":                  {csrf},
		"client_id":             {reg.ClientID},
		"redirect_uri":          {"https://gemini.google.com/oauth/callback"},
		"state":                 {"st-999"},
		"code_challenge":        {challenge},
		"code_challenge_method": {"S256"},
		"response_type":         {"code"},
		"scope":                 {"mcp"},
		"password":              {"synthetic-test-password"},
		"decision":              {"approve"},
	}
	postReq, _ := http.NewRequest(http.MethodPost, asMeta.AuthorizationEndpoint, strings.NewReader(form.Encode()))
	postReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	postReq.Header.Set("Origin", b.url)
	resp, err = noRedirect.Do(postReq)
	if err != nil || resp.StatusCode != http.StatusFound {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("POST authorize failed: %v status=%d body=%s", err, resp.StatusCode, string(body))
	}
	loc, err := url.Parse(resp.Header.Get("Location"))
	resp.Body.Close()
	if err != nil || loc.Query().Get("state") != "st-999" || loc.Query().Get("code") == "" {
		t.Fatalf("unexpected redirect location: %v", loc)
	}
	code := loc.Query().Get("code")

	// 4. Exchange code for access + refresh token
	tokResp, err := http.PostForm(asMeta.TokenEndpoint, url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"client_id":     {reg.ClientID},
		"redirect_uri":  {"https://gemini.google.com/oauth/callback"},
		"code_verifier": {verifier},
	})
	if err != nil || tokResp.StatusCode != 200 {
		t.Fatalf("token exchange failed: %v %+v", err, tokResp)
	}
	var tokens struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
	}
	_ = json.NewDecoder(tokResp.Body).Decode(&tokens)
	tokResp.Body.Close()
	if tokens.AccessToken == "" || tokens.RefreshToken == "" {
		t.Fatalf("missing tokens: %+v", tokens)
	}

	// 5. Connect to MCP using OAuth access token
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	mcpClient := mcp.NewClient(&mcp.Implementation{Name: "gemini-oauth", Version: "1"}, nil)
	session, err := mcpClient.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint:   b.url + "/mcp",
		HTTPClient: &http.Client{Transport: bearerTransport{token: tokens.AccessToken}},
		MaxRetries: -1,
	}, nil)
	if err != nil {
		t.Fatalf("MCP connect with OAuth token failed: %v", err)
	}
	defer session.Close()
	res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "discover_entries", Arguments: map[string]any{}})
	if err != nil {
		t.Fatalf("discover_entries failed: %v", err)
	}
	disc := toolOutput[discoverResult](t, res)
	if len(disc.Entries) != 1 {
		t.Fatalf("expected 1 entry, got %+v", disc)
	}

	// 6. Refresh token rotates cleanly
	refResp, err := http.PostForm(asMeta.TokenEndpoint, url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {tokens.RefreshToken},
		"client_id":     {reg.ClientID},
	})
	if err != nil || refResp.StatusCode != 200 {
		t.Fatalf("refresh failed: %v %+v", err, refResp)
	}
	var refreshed struct {
		AccessToken string `json:"access_token"`
	}
	_ = json.NewDecoder(refResp.Body).Decode(&refreshed)
	refResp.Body.Close()
	if refreshed.AccessToken == "" || refreshed.AccessToken == tokens.AccessToken {
		t.Fatalf("expected rotated access token, got %+v", refreshed)
	}

	// 7. Re-authenticate browser after unlock and revoke OAuth client
	code2, _ := b.request("POST", "/api/vault/unlock", map[string]string{"password": "synthetic-test-password"}, b.csrf)
	if code2 != 200 {
		t.Fatalf("re-auth browser failed: %d", code2)
	}
	code2, listRaw := b.request("GET", "/api/oauth/clients", nil, "")
	if code2 != 200 || !strings.Contains(string(listRaw), "Gemini Web") {
		t.Fatalf("expected OAuth client in list: %d %s", code2, string(listRaw))
	}
	code2, _ = b.request("POST", "/api/oauth/clients/revoke", map[string]string{"id": reg.ClientID}, b.csrf)
	if code2 != 200 {
		t.Fatalf("revoke OAuth client failed: %d", code2)
	}
	if _, ok := b.app.oauth.Authenticate(refreshed.AccessToken); ok {
		t.Fatal("revoked OAuth access token still accepted")
	}
}

func TestFeishuCardSynchronousApprovalForReadCreateDelete(t *testing.T) {
	b := setupHTTP(t)
	b.seed()

	// Channel that receives Feishu approve button values whenever the server sends a card.
	approveValues := make(chan map[string]any, 4)
	feishuMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/open-apis/auth/v3/tenant_access_token/internal":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "tenant_access_token": "tok-1", "expire": 3600})
		case "/open-apis/im/v1/messages":
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			var card struct {
				Elements []struct {
					Actions []struct {
						Value map[string]any `json:"value"`
					} `json:"actions"`
				} `json:"elements"`
			}
			_ = json.Unmarshal([]byte(body["content"]), &card)
			if len(card.Elements) >= 2 && len(card.Elements[1].Actions) >= 1 {
				approveValues <- card.Elements[1].Actions[0].Value
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]string{"message_id": "om_1"}})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0})
		}
	}))
	defer feishuMock.Close()

	secret := "app-secret"
	vtok := "feishu-verify-tok"
	if err := b.app.FeishuNotifier().Save(feishu.UpdateConfig{
		Enabled:           true,
		AppID:             "cli_test",
		AppSecret:         &secret,
		ReceiveIDType:     "open_id",
		ReceiveID:         "ou_admin",
		VerificationToken: &vtok,
		BaseURL:           feishuMock.URL,
	}); err != nil {
		t.Fatal(err)
	}

	_, token, err := b.app.clients.Add("Gemini Remote")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	mcpClient := mcp.NewClient(&mcp.Implementation{Name: "gemini-feishu", Version: "1"}, nil)
	session, err := mcpClient.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint:   b.url + "/mcp",
		HTTPClient: &http.Client{Transport: bearerTransport{token: token}},
		MaxRetries: -1,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()

	autoApproveNextCard := func() {
		go func() {
			val := <-approveValues
			cbBody, _ := json.Marshal(map[string]any{
				"schema": "2.0",
				"header": map[string]string{"event_type": "card.action.trigger", "token": vtok},
				"event":  map[string]any{"action": map[string]any{"value": val}},
			})
			resp, err := http.Post(b.url+"/api/webhooks/feishu", "application/json", bytes.NewReader(cbBody))
			if err == nil {
				resp.Body.Close()
			}
		}()
	}

	// 1. Read (ask) approved synchronously via Feishu card
	autoApproveNextCard()
	readRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "read_entries",
		Arguments: map[string]any{"entries": []map[string]any{{"key": "demo/deploy", "include_value": true}}},
	})
	if err != nil {
		t.Fatalf("read_entries failed: %v", err)
	}
	readOut := toolOutput[access.Result](t, readRes)
	if readOut.State != "complete" || len(readOut.Reads) != 1 || *readOut.Reads[0].Value != "SYNTHETIC_PRIVATE_VALUE" {
		t.Fatalf("expected synchronous approved read via Feishu, got %+v", readOut)
	}

	// 2. Create draft with new group approved synchronously via Feishu card
	autoApproveNextCard()
	createRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "create_entries",
		Arguments: map[string]any{"entries": []map[string]any{{
			"key":         "ai/new-note",
			"description": "Created by AI draft",
			"group":       "AI草稿组",
			"value":       "Draft content",
			"format":      "markdown",
		}}},
	})
	if err != nil {
		t.Fatalf("create_entries failed: %v", err)
	}
	createOut := toolOutput[access.Result](t, createRes)
	if createOut.State != "complete" || len(createOut.Changes) != 1 || createOut.Changes[0].Key != "ai/new-note" {
		t.Fatalf("expected synchronous approved create via Feishu, got %+v", createOut)
	}
	created, err := b.app.Vault.Get("ai/new-note")
	if err != nil || created.ReadPolicy != vault.Ask || created.WritePolicy != vault.Ask || created.Group != "AI草稿组" {
		t.Fatalf("unexpected created entry: %+v err=%v", created, err)
	}

	// 3. Delete request approved synchronously via Feishu card
	autoApproveNextCard()
	delRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "delete_entries",
		Arguments: map[string]any{"entries": []map[string]any{{
			"key":               "ai/new-note",
			"expected_revision": created.Revision,
		}}},
	})
	if err != nil {
		t.Fatalf("delete_entries failed: %v", err)
	}
	delOut := toolOutput[access.Result](t, delRes)
	if delOut.State != "complete" || len(delOut.Changes) != 1 || !delOut.Changes[0].Deleted {
		t.Fatalf("expected synchronous approved delete via Feishu, got %+v", delOut)
	}
	if _, err := b.app.Vault.Get("ai/new-note"); err != vault.ErrDeleted {
		t.Fatalf("expected deleted entry in trash, got err=%v", err)
	}
}

func TestMCPActivityRenewsInactivityLock(t *testing.T) {
	b := setupHTTP(t)
	b.seed()
	clock := time.Now()
	b.app.idle.mu.Lock()
	b.app.idle.now = func() time.Time { return clock }
	b.app.idle.mu.Unlock()

	code, _ := b.request("POST", "/api/settings", ServerSettings{InactivityLockDays: 7}, b.csrf)
	if code != 200 {
		t.Fatalf("settings failed: %d", code)
	}
	_, token, err := b.app.clients.Add("mcp-active")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	mcpClient := mcp.NewClient(&mcp.Implementation{Name: "active-client", Version: "1"}, nil)
	session, err := mcpClient.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint:   b.url + "/mcp",
		HTTPClient: &http.Client{Transport: bearerTransport{token: token}},
		MaxRetries: -1,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()

	// Advance 5 days and make an MCP call -> renews inactivity deadline!
	b.app.idle.mu.Lock()
	clock = clock.Add(5 * 24 * time.Hour)
	b.app.idle.mu.Unlock()
	if _, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "discover_entries", Arguments: map[string]any{}}); err != nil {
		t.Fatal(err)
	}

	// Advance another 5 days (10 days total from start, 5 days from last MCP call) -> still unlocked!
	b.app.idle.mu.Lock()
	clock = clock.Add(5 * 24 * time.Hour)
	b.app.idle.mu.Unlock()
	b.app.ExpireIdle()
	if b.app.Vault.Locked() {
		t.Fatal("vault locked despite recent MCP activity")
	}

	// Advance another 3 days (8 days since last MCP call > 7 days) -> locks automatically!
	b.app.idle.mu.Lock()
	clock = clock.Add(3 * 24 * time.Hour)
	b.app.idle.mu.Unlock()
	b.app.ExpireIdle()
	if !b.app.Vault.Locked() {
		t.Fatal("vault did not auto-lock after 7+ days of inactivity")
	}
	if b.app.getLockReason() == "" {
		t.Fatal("expected lock_reason after inactivity auto-lock")
	}
}

type hostBearerTransport struct {
	host  string
	token string
}

func (t hostBearerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	clone := r.Clone(r.Context())
	clone.Host = t.host
	clone.Header.Set("Authorization", "Bearer "+t.token)
	return http.DefaultTransport.RoundTrip(clone)
}

func TestRemoteMCPReverseProxyPublicHostOnLoopback(t *testing.T) {
	v := vault.New(t.TempDir())
	if err := v.Init("synthetic-test-password"); err != nil {
		t.Fatal(err)
	}
	desc := "proxy test"
	val := "secret"
	if _, err := v.Commit([]vault.Change{{Key: "proxy/entry", Description: &desc, Value: &val}}, true, true); err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewUnstartedServer(nil)
	app, err := New(v, t.TempDir(), "https://foliochest.example.com", fstest.MapFS{"index.html": &fstest.MapFile{Data: []byte("<html></html>")}})
	if err != nil {
		t.Fatal(err)
	}
	ts.Config.Handler = app
	ts.Start()
	t.Cleanup(ts.Close)

	_, token, err := app.clients.Add("proxied-client")
	if err != nil {
		t.Fatal(err)
	}

	// Mismatched Host is still rejected by Server.ServeHTTP DNS-rebinding check.
	badReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/mcp", strings.NewReader(`{}`))
	badReq.Host = "evil.example.com"
	badReq.Header.Set("Authorization", "Bearer "+token)
	badResp, err := http.DefaultClient.Do(badReq)
	if err != nil {
		t.Fatal(err)
	}
	badResp.Body.Close()
	if badResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for mismatched Host, got %d", badResp.StatusCode)
	}

	// Matching configured public Host on a 127.0.0.1 listener must succeed.
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	mcpClient := mcp.NewClient(&mcp.Implementation{Name: "antigravity-proxy", Version: "1"}, nil)
	session, err := mcpClient.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint:   ts.URL + "/mcp",
		HTTPClient: &http.Client{Transport: hostBearerTransport{host: "foliochest.example.com", token: token}},
		MaxRetries: -1,
	}, nil)
	if err != nil {
		t.Fatalf("MCP connect via reverse-proxied public Host failed: %v", err)
	}
	defer session.Close()
	res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "discover_entries", Arguments: map[string]any{}})
	if err != nil {
		t.Fatalf("discover_entries via reverse-proxied public Host failed: %v", err)
	}
	disc := toolOutput[discoverResult](t, res)
	if len(disc.Entries) != 1 || disc.Entries[0].Key != "proxy/entry" {
		t.Fatalf("unexpected discover result: %+v", disc)
	}
}

