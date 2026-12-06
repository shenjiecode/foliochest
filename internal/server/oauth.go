package server

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/shenjiecode/keyfolio/internal/access"
	"github.com/shenjiecode/keyfolio/internal/fsutil"
)

const (
	oauthAccessTTL  = 24 * time.Hour
	oauthRefreshTTL = 90 * 24 * time.Hour
	oauthCodeTTL    = 5 * time.Minute
	oauthPendingTTL = 30 * time.Minute
)

type OAuthClient struct {
	ID           string    `json:"id"`
	Name         string    `json:"name"`
	RedirectURIs []string  `json:"redirect_uris"`
	SecretHash   string    `json:"secret_hash,omitempty"`
	TokenAuth    string    `json:"token_endpoint_auth_method"`
	CreatedAt    time.Time `json:"created_at"`
	LastUsedAt   time.Time `json:"last_used_at,omitempty"`
}

type oauthToken struct {
	ClientID       string    `json:"client_id"`
	AccessHash     string    `json:"access_hash"`
	AccessExpires  time.Time `json:"access_expires"`
	RefreshHash    string    `json:"refresh_hash"`
	RefreshExpires time.Time `json:"refresh_expires"`
	Resource       string    `json:"resource,omitempty"`
}

type oauthDisk struct {
	Clients []OAuthClient `json:"clients"`
	Tokens  []oauthToken  `json:"tokens"`
}

type pendingOAuthClient struct {
	client  OAuthClient
	expires time.Time
}

type oauthAuthCode struct {
	clientID      string
	redirectURI   string
	codeChallenge string
	resource      string
	scope         string
	expires       time.Time
}

type oauthStore struct {
	mu      sync.Mutex
	path    string
	clients map[string]OAuthClient
	pending map[string]pendingOAuthClient
	codes   map[string]oauthAuthCode
	tokens  []oauthToken
}

func newOAuthStore(dir string) (*oauthStore, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	st := &oauthStore{
		path:    filepath.Join(dir, "oauth.json"),
		clients: map[string]OAuthClient{},
		pending: map[string]pendingOAuthClient{},
		codes:   map[string]oauthAuthCode{},
		tokens:  []oauthToken{},
	}
	raw, err := fsutil.ReadBounded(st.path, 2<<20)
	if os.IsNotExist(err) {
		return st, nil
	}
	if err != nil {
		return nil, err
	}
	var disk oauthDisk
	if err := json.Unmarshal(raw, &disk); err != nil {
		return nil, errors.New("OAuth 配置文件 oauth.json 损坏，请备份后检查")
	}
	for _, c := range disk.Clients {
		st.clients[c.ID] = c
	}
	st.tokens = disk.Tokens
	return st, nil
}

func oauthHash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func (st *oauthStore) saveLocked() error {
	now := time.Now().UTC()
	activeTokens := make([]oauthToken, 0, len(st.tokens))
	for _, t := range st.tokens {
		if now.Before(t.RefreshExpires) || now.Before(t.AccessExpires) {
			activeTokens = append(activeTokens, t)
		}
	}
	st.tokens = activeTokens
	clients := make([]OAuthClient, 0, len(st.clients))
	for _, c := range st.clients {
		clients = append(clients, c)
	}
	slices.SortFunc(clients, func(a, b OAuthClient) int {
		if a.CreatedAt.Before(b.CreatedAt) {
			return -1
		}
		if a.CreatedAt.After(b.CreatedAt) {
			return 1
		}
		return strings.Compare(a.ID, b.ID)
	})
	raw, err := json.MarshalIndent(oauthDisk{Clients: clients, Tokens: st.tokens}, "", "  ")
	if err != nil {
		return err
	}
	return fsutil.WriteFile(st.path, raw)
}

func (st *oauthStore) pruneLocked(now time.Time) {
	for id, p := range st.pending {
		if now.After(p.expires) {
			delete(st.pending, id)
		}
	}
	for code, c := range st.codes {
		if now.After(c.expires) {
			delete(st.codes, code)
		}
	}
}

func validRedirectURI(raw string) bool {
	if raw == "" || len(raw) > 2048 || strings.ContainsAny(raw, "\r\n\t ") {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Fragment != "" {
		return false
	}
	scheme := strings.ToLower(u.Scheme)
	switch scheme {
	case "https":
		return u.Host != ""
	case "http":
		host := u.Hostname()
		if host == "localhost" {
			return true
		}
		ip := net.ParseIP(host)
		return ip != nil && ip.IsLoopback()
	case "javascript", "data", "file", "vbscript", "blob":
		return false
	default:
		// RFC 8252 native/mobile custom URI schemes (e.g. cursor://, myapp://)
		for i, ch := range scheme {
			valid := (ch >= 'a' && ch <= 'z') || (i > 0 && ((ch >= '0' && ch <= '9') || ch == '+' || ch == '-' || ch == '.'))
			if !valid {
				return false
			}
		}
		return true
	}
}

func (st *oauthStore) Register(name string, redirectURIs []string, authMethod string) (OAuthClient, string, error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	now := time.Now().UTC()
	st.pruneLocked(now)
	if len(redirectURIs) == 0 || len(redirectURIs) > 10 {
		return OAuthClient{}, "", errors.New("redirect_uris 必须包含 1–10 个有效地址")
	}
	cleaned := make([]string, 0, len(redirectURIs))
	for _, uri := range redirectURIs {
		if !validRedirectURI(uri) {
			return OAuthClient{}, "", errors.New("存在不受支持的 redirect_uri")
		}
		if !slices.Contains(cleaned, uri) {
			cleaned = append(cleaned, uri)
		}
	}
	name = strings.TrimSpace(name)
	if name == "" {
		if u, err := url.Parse(cleaned[0]); err == nil && u.Host != "" {
			name = u.Host
		} else {
			name = "MCP 客户端"
		}
	}
	if len(name) > 120 {
		name = name[:120]
	}
	if authMethod == "" {
		authMethod = "none"
	}
	if authMethod != "none" && authMethod != "client_secret_post" && authMethod != "client_secret_basic" {
		return OAuthClient{}, "", errors.New("不支持的 token_endpoint_auth_method")
	}
	if len(st.pending) >= 64 {
		// Evict oldest unapproved dynamic client registration.
		var oldestID string
		var oldestTime time.Time
		for id, p := range st.pending {
			if oldestID == "" || p.expires.Before(oldestTime) {
				oldestID = id
				oldestTime = p.expires
			}
		}
		if oldestID != "" {
			delete(st.pending, oldestID)
		}
	}
	client := OAuthClient{
		ID:           "oa_" + access.ID()[:24],
		Name:         name,
		RedirectURIs: cleaned,
		TokenAuth:    authMethod,
		CreatedAt:    now,
	}
	secret := ""
	if authMethod != "none" {
		secret = "kfs_" + access.ID()
		client.SecretHash = oauthHash(secret)
	}
	st.pending[client.ID] = pendingOAuthClient{client: client, expires: now.Add(oauthPendingTTL)}
	client.SecretHash = ""
	return client, secret, nil
}

func (st *oauthStore) LookupClient(clientID string) (OAuthClient, bool) {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.pruneLocked(time.Now().UTC())
	if c, ok := st.clients[clientID]; ok {
		c.SecretHash = ""
		return c, true
	}
	if p, ok := st.pending[clientID]; ok {
		c := p.client
		c.SecretHash = ""
		return c, true
	}
	return OAuthClient{}, false
}

func (st *oauthStore) ApproveAndIssueCode(clientID, redirectURI, challenge, resource, scope string) (string, error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	now := time.Now().UTC()
	st.pruneLocked(now)
	c, persisted := st.clients[clientID]
	if !persisted {
		p, ok := st.pending[clientID]
		if !ok {
			return "", errors.New("客户端注册已过期，请在客户端重新发起授权")
		}
		if len(st.clients) >= 64 {
			return "", errors.New("已授权的 OAuth 客户端数量已达上限（64），请先撤销旧客户端")
		}
		c = p.client
		st.clients[clientID] = c
		delete(st.pending, clientID)
		if err := st.saveLocked(); err != nil {
			delete(st.clients, clientID)
			return "", err
		}
	}
	if !slices.Contains(c.RedirectURIs, redirectURI) {
		return "", errors.New("redirect_uri 与客户端注册信息不匹配")
	}
	if len(st.codes) >= 64 {
		return "", errors.New("待换取授权码过多，请稍后重试")
	}
	code := "kfc_" + access.ID()
	st.codes[code] = oauthAuthCode{
		clientID:      clientID,
		redirectURI:   redirectURI,
		codeChallenge: challenge,
		resource:      resource,
		scope:         scope,
		expires:       now.Add(oauthCodeTTL),
	}
	return code, nil
}

func verifyPKCES256(verifier, challenge string) bool {
	if len(verifier) < 43 || len(verifier) > 128 || challenge == "" {
		return false
	}
	sum := sha256.Sum256([]byte(verifier))
	computed := base64.RawURLEncoding.EncodeToString(sum[:])
	return subtle.ConstantTimeCompare([]byte(computed), []byte(challenge)) == 1
}

func (st *oauthStore) ExchangeCode(code, clientID, clientSecret, redirectURI, codeVerifier string) (string, string, int, error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	now := time.Now().UTC()
	st.pruneLocked(now)
	entry, ok := st.codes[code]
	if !ok {
		return "", "", 0, errors.New("invalid_grant")
	}
	// Consume code immediately on first attempt.
	delete(st.codes, code)
	if entry.clientID != clientID || entry.redirectURI != redirectURI {
		return "", "", 0, errors.New("invalid_grant")
	}
	c, ok := st.clients[clientID]
	if !ok {
		return "", "", 0, errors.New("invalid_client")
	}
	if c.SecretHash != "" && subtle.ConstantTimeCompare([]byte(c.SecretHash), []byte(oauthHash(clientSecret))) != 1 {
		return "", "", 0, errors.New("invalid_client")
	}
	if !verifyPKCES256(codeVerifier, entry.codeChallenge) {
		return "", "", 0, errors.New("invalid_grant")
	}
	return st.issueTokensLocked(c, entry.resource, now)
}

func (st *oauthStore) Refresh(refreshToken, clientID, clientSecret string) (string, string, int, error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	now := time.Now().UTC()
	hash := oauthHash(refreshToken)
	idx := -1
	for i, t := range st.tokens {
		if subtle.ConstantTimeCompare([]byte(t.RefreshHash), []byte(hash)) == 1 {
			idx = i
			break
		}
	}
	if idx < 0 {
		return "", "", 0, errors.New("invalid_grant")
	}
	old := st.tokens[idx]
	if now.After(old.RefreshExpires) {
		st.tokens = append(st.tokens[:idx], st.tokens[idx+1:]...)
		_ = st.saveLocked()
		return "", "", 0, errors.New("invalid_grant")
	}
	if clientID != "" && old.ClientID != clientID {
		return "", "", 0, errors.New("invalid_grant")
	}
	c, ok := st.clients[old.ClientID]
	if !ok {
		return "", "", 0, errors.New("invalid_client")
	}
	if c.SecretHash != "" && subtle.ConstantTimeCompare([]byte(c.SecretHash), []byte(oauthHash(clientSecret))) != 1 {
		return "", "", 0, errors.New("invalid_client")
	}
	st.tokens = append(st.tokens[:idx], st.tokens[idx+1:]...)
	return st.issueTokensLocked(c, old.Resource, now)
}

func (st *oauthStore) issueTokensLocked(c OAuthClient, resource string, now time.Time) (string, string, int, error) {
	accessTok := "kf_oa_" + access.ID()
	refreshTok := "kf_or_" + access.ID()
	// Keep at most 4 active token pairs per client.
	kept := make([]oauthToken, 0, len(st.tokens)+1)
	sameClient := 0
	for i := len(st.tokens) - 1; i >= 0; i-- {
		t := st.tokens[i]
		if t.ClientID == c.ID {
			sameClient++
			if sameClient >= 4 {
				continue
			}
		}
		kept = append(kept, t)
	}
	slices.Reverse(kept)
	kept = append(kept, oauthToken{
		ClientID:       c.ID,
		AccessHash:     oauthHash(accessTok),
		AccessExpires:  now.Add(oauthAccessTTL),
		RefreshHash:    oauthHash(refreshTok),
		RefreshExpires: now.Add(oauthRefreshTTL),
		Resource:       resource,
	})
	st.tokens = kept
	c.LastUsedAt = now
	st.clients[c.ID] = c
	if err := st.saveLocked(); err != nil {
		return "", "", 0, err
	}
	return accessTok, refreshTok, int(oauthAccessTTL.Seconds()), nil
}

func (st *oauthStore) Authenticate(token string) (Client, bool) {
	st.mu.Lock()
	defer st.mu.Unlock()
	now := time.Now().UTC()
	hash := oauthHash(token)
	for _, t := range st.tokens {
		if now.Before(t.AccessExpires) && subtle.ConstantTimeCompare([]byte(t.AccessHash), []byte(hash)) == 1 {
			if c, ok := st.clients[t.ClientID]; ok {
				return Client{ID: "oauth-" + c.ID, Name: c.Name, CreatedAt: c.CreatedAt}, true
			}
		}
	}
	return Client{}, false
}

func (st *oauthStore) ListClients() []OAuthClient {
	st.mu.Lock()
	defer st.mu.Unlock()
	out := make([]OAuthClient, 0, len(st.clients))
	for _, c := range st.clients {
		c.SecretHash = ""
		out = append(out, c)
	}
	slices.SortFunc(out, func(a, b OAuthClient) int {
		if a.CreatedAt.Before(b.CreatedAt) {
			return -1
		}
		if a.CreatedAt.After(b.CreatedAt) {
			return 1
		}
		return strings.Compare(a.ID, b.ID)
	})
	return out
}

func (st *oauthStore) RevokeClient(clientID string) error {
	st.mu.Lock()
	defer st.mu.Unlock()
	delete(st.clients, clientID)
	delete(st.pending, clientID)
	next := make([]oauthToken, 0, len(st.tokens))
	for _, t := range st.tokens {
		if t.ClientID != clientID {
			next = append(next, t)
		}
	}
	st.tokens = next
	return st.saveLocked()
}

func setOAuthCORS(w http.ResponseWriter) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
	w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, MCP-Protocol-Version, Mcp-Session-Id")
}

func (s *Server) serveProtectedResourceMetadata(w http.ResponseWriter, r *http.Request) {
	setOAuthCORS(w)
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if !method(w, r, http.MethodGet) {
		return
	}
	writeJSON(w, map[string]any{
		"resource":                 s.baseURL + "/mcp",
		"authorization_servers":    []string{s.baseURL},
		"bearer_methods_supported": []string{"header"},
		"scopes_supported":         []string{"mcp"},
	})
}

func (s *Server) serveAuthServerMetadata(w http.ResponseWriter, r *http.Request) {
	setOAuthCORS(w)
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if !method(w, r, http.MethodGet) {
		return
	}
	writeJSON(w, map[string]any{
		"issuer":                                s.baseURL,
		"authorization_endpoint":                s.baseURL + "/oauth/authorize",
		"token_endpoint":                        s.baseURL + "/oauth/token",
		"registration_endpoint":                 s.baseURL + "/oauth/register",
		"response_types_supported":              []string{"code"},
		"grant_types_supported":                 []string{"authorization_code", "refresh_token"},
		"code_challenge_methods_supported":      []string{"S256"},
		"token_endpoint_auth_methods_supported": []string{"none", "client_secret_post", "client_secret_basic"},
		"scopes_supported":                      []string{"mcp"},
	})
}

func (s *Server) serveOAuthRegister(w http.ResponseWriter, r *http.Request) {
	setOAuthCORS(w)
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if !method(w, r, http.MethodPost) {
		return
	}
	var in struct {
		ClientName              string   `json:"client_name"`
		RedirectURIs            []string `json:"redirect_uris"`
		GrantTypes              []string `json:"grant_types"`
		ResponseTypes           []string `json:"response_types"`
		TokenEndpointAuthMethod string   `json:"token_endpoint_auth_method"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 32<<10)
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		oauthJSONError(w, http.StatusBadRequest, "invalid_client_metadata", "注册请求 JSON 格式无效")
		return
	}
	c, secret, err := s.oauth.Register(in.ClientName, in.RedirectURIs, in.TokenEndpointAuthMethod)
	if err != nil {
		oauthJSONError(w, http.StatusBadRequest, "invalid_client_metadata", err.Error())
		return
	}
	resp := map[string]any{
		"client_id":                  c.ID,
		"client_name":                c.Name,
		"redirect_uris":              c.RedirectURIs,
		"grant_types":                []string{"authorization_code", "refresh_token"},
		"response_types":             []string{"code"},
		"token_endpoint_auth_method": c.TokenAuth,
		"client_id_issued_at":        c.CreatedAt.Unix(),
	}
	if secret != "" {
		resp["client_secret"] = secret
		resp["client_secret_expires_at"] = 0
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(resp)
}

func (s *Server) serveOAuthToken(w http.ResponseWriter, r *http.Request) {
	setOAuthCORS(w)
	w.Header().Set("Pragma", "no-cache")
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if !method(w, r, http.MethodPost) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 32<<10)
	var grantType, code, redirectURI, clientID, clientSecret, codeVerifier, refreshToken string
	if strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		var body map[string]string
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			oauthJSONError(w, http.StatusBadRequest, "invalid_request", "无效的 JSON 请求")
			return
		}
		grantType = body["grant_type"]
		code = body["code"]
		redirectURI = body["redirect_uri"]
		clientID = body["client_id"]
		clientSecret = body["client_secret"]
		codeVerifier = body["code_verifier"]
		refreshToken = body["refresh_token"]
	} else {
		if err := r.ParseForm(); err != nil {
			oauthJSONError(w, http.StatusBadRequest, "invalid_request", "无效的表单请求")
			return
		}
		grantType = r.FormValue("grant_type")
		code = r.FormValue("code")
		redirectURI = r.FormValue("redirect_uri")
		clientID = r.FormValue("client_id")
		clientSecret = r.FormValue("client_secret")
		codeVerifier = r.FormValue("code_verifier")
		refreshToken = r.FormValue("refresh_token")
	}
	if basicID, basicSecret, ok := r.BasicAuth(); ok {
		if clientID == "" {
			clientID = basicID
		}
		if clientSecret == "" {
			clientSecret = basicSecret
		}
	}

	var accessTok, refreshTok string
	var expiresIn int
	var err error
	switch grantType {
	case "authorization_code":
		accessTok, refreshTok, expiresIn, err = s.oauth.ExchangeCode(code, clientID, clientSecret, redirectURI, codeVerifier)
	case "refresh_token":
		accessTok, refreshTok, expiresIn, err = s.oauth.Refresh(refreshToken, clientID, clientSecret)
	default:
		oauthJSONError(w, http.StatusBadRequest, "unsupported_grant_type", "仅支持 authorization_code 与 refresh_token")
		return
	}
	if err != nil {
		status := http.StatusBadRequest
		codeName := err.Error()
		if codeName == "invalid_client" {
			status = http.StatusUnauthorized
		} else if codeName != "invalid_grant" {
			codeName = "server_error"
			status = http.StatusInternalServerError
		}
		oauthJSONError(w, status, codeName, "令牌签发失败")
		return
	}
	writeJSON(w, map[string]any{
		"access_token":  accessTok,
		"token_type":    "Bearer",
		"expires_in":    expiresIn,
		"refresh_token": refreshTok,
		"scope":         "mcp",
	})
}

func oauthJSONError(w http.ResponseWriter, status int, code, desc string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{
		"error":             code,
		"error_description": desc,
	})
}

type oauthPageData struct {
	Nonce         string
	CSRF          string
	ClientID      string
	ClientName    string
	RedirectURI   string
	RedirectHost  string
	State         string
	CodeChallenge string
	Scope         string
	Resource      string
	VaultExists   bool
	Authenticated bool
	Error         string
}

var oauthConsentTmpl = template.Must(template.New("oauth").Parse(`<!doctype html>
<html lang="zh-CN">
<head>
<meta charset="utf-8" />
<meta name="viewport" content="width=device-width,initial-scale=1" />
<title>授权接入 · FolioChest 资料匣</title>
<style nonce="{{.Nonce}}">
*{box-sizing:border-box}
body{margin:0;min-height:100vh;display:flex;align-items:center;justify-content:center;padding:24px;background:#FBFAFC;color:#24212B;font-family:-apple-system,BlinkMacSystemFont,"Segoe UI",Roboto,sans-serif}
.card{width:100%;max-width:440px;background:#fff;border:1px solid #E5E1EC;border-radius:14px;padding:28px;box-shadow:0 4px 20px rgba(36,33,43,.06)}
h1{margin:0 0 8px;font-size:20px;font-weight:600}
p{margin:0 0 16px;color:#67616E;font-size:14px;line-height:1.55}
.meta{background:#F8F6FC;border:1px solid #EAE4F5;border-radius:10px;padding:14px 16px;margin:16px 0;font-size:13px}
.meta div{margin:4px 0;word-break:break-all}
.meta strong{color:#24212B}
label{display:block;font-size:13px;font-weight:500;margin-bottom:6px}
input[type=password]{width:100%;padding:10px 12px;border:1px solid #D8D2E3;border-radius:8px;font-size:14px;margin-bottom:14px}
input[type=password]:focus{outline:2px solid #6941C6;border-color:#6941C6}
.err{background:#FEF2F2;border:1px solid #FECACA;color:#B91C1C;border-radius:8px;padding:10px 12px;font-size:13px;margin-bottom:14px}
.actions{display:flex;gap:10px;justify-content:flex-end;margin-top:18px}
button{padding:10px 18px;border-radius:8px;font-size:14px;font-weight:500;cursor:pointer;border:1px solid #D8D2E3;background:#fff;color:#24212B}
button.primary{background:#6941C6;border-color:#6941C6;color:#fff}
button.primary:hover{background:#5B35B2}
a{color:#6941C6;text-decoration:none}
</style>
</head>
<body>
<main class="card">
<h1>授权 MCP 客户端接入</h1>
<p>确认后，该客户端可通过远程 MCP 访问已解锁的资料匣，仍严格受单条资料权限与审批控制。</p>
<div class="meta">
  <div><strong>客户端：</strong>{{.ClientName}}</div>
  <div><strong>回调地址：</strong>{{.RedirectHost}}</div>
  <div><strong>权限范围：</strong>远程 MCP（不含网页管理与解锁权限）</div>
</div>
{{if .Error}}<div class="err">{{.Error}}</div>{{end}}
{{if not .VaultExists}}
<div class="err">资料库尚未初始化，请先在<a href="/">资料匣网页</a>创建或接入资料库。</div>
{{else}}
<form method="POST" action="/oauth/authorize">
  <input type="hidden" name="csrf" value="{{.CSRF}}" />
  <input type="hidden" name="client_id" value="{{.ClientID}}" />
  <input type="hidden" name="redirect_uri" value="{{.RedirectURI}}" />
  <input type="hidden" name="state" value="{{.State}}" />
  <input type="hidden" name="code_challenge" value="{{.CodeChallenge}}" />
  <input type="hidden" name="code_challenge_method" value="S256" />
  <input type="hidden" name="response_type" value="code" />
  <input type="hidden" name="scope" value="{{.Scope}}" />
  <input type="hidden" name="resource" value="{{.Resource}}" />
  {{if not .Authenticated}}
  <label for="master-password">输入主密码以解锁并批准接入</label>
  <input id="master-password" name="password" type="password" autocomplete="current-password" required autofocus />
  {{end}}
  <div class="actions">
    <button type="submit" name="decision" value="deny" formnovalidate>拒绝</button>
    <button type="submit" name="decision" value="approve" class="primary">{{if .Authenticated}}允许接入{{else}}解锁并允许接入{{end}}</button>
  </div>
</form>
{{end}}
</main>
</body>
</html>`))

func (s *Server) serveOAuthAuthorize(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		method(w, r, http.MethodGet)
		return
	}
	if r.Method == http.MethodPost {
		r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
		if err := r.ParseForm(); err != nil {
			http.Error(w, "无效的授权表单", http.StatusBadRequest)
			return
		}
	}
	param := func(k string) string {
		if r.Method == http.MethodPost {
			return r.FormValue(k)
		}
		return r.URL.Query().Get(k)
	}
	clientID := param("client_id")
	redirectURI := param("redirect_uri")
	responseType := param("response_type")
	challenge := param("code_challenge")
	challengeMethod := param("code_challenge_method")
	state := param("state")
	scope := param("scope")
	resource := param("resource")

	client, ok := s.oauth.LookupClient(clientID)
	if !ok || !slices.Contains(client.RedirectURIs, redirectURI) {
		http.Error(w, "无效的客户端或回调地址（client_id / redirect_uri）", http.StatusBadRequest)
		return
	}
	if responseType != "code" {
		redirectOAuthError(w, r, redirectURI, state, "unsupported_response_type", "仅支持 authorization code")
		return
	}
	if challenge == "" || challengeMethod != "S256" {
		redirectOAuthError(w, r, redirectURI, state, "invalid_request", "必须使用 PKCE S256")
		return
	}

	sessionID, session := s.session(w, r, true)
	if session == nil {
		http.Error(w, "无法建立网页会话，请稍后重试", http.StatusServiceUnavailable)
		return
	}

	render := func(errMsg string, status int) {
		nonce := access.ID()
		w.Header().Set("Content-Security-Policy", contentSecurityPolicy(nonce))
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if status != http.StatusOK {
			w.WriteHeader(status)
		}
		hostDisplay := redirectURI
		if u, err := url.Parse(redirectURI); err == nil && u.Host != "" {
			hostDisplay = u.Scheme + "://" + u.Host
		}
		_ = oauthConsentTmpl.Execute(w, oauthPageData{
			Nonce:         nonce,
			CSRF:          session.CSRF,
			ClientID:      clientID,
			ClientName:    client.Name,
			RedirectURI:   redirectURI,
			RedirectHost:  hostDisplay,
			State:         state,
			CodeChallenge: challenge,
			Scope:         scope,
			Resource:      resource,
			VaultExists:   s.Vault.Status().Exists,
			Authenticated: s.authorized(session),
			Error:         errMsg,
		})
	}

	if r.Method == http.MethodGet {
		render("", http.StatusOK)
		return
	}

	if subtle.ConstantTimeCompare([]byte(r.FormValue("csrf")), []byte(session.CSRF)) != 1 {
		render("页面校验已过期，请重新点击确认。", http.StatusForbidden)
		return
	}
	if r.FormValue("decision") != "approve" {
		redirectOAuthError(w, r, redirectURI, state, "access_denied", "用户拒绝授权")
		return
	}
	if !s.authorized(session) {
		password := r.FormValue("password")
		if err := s.unlockPassword(password); err != nil {
			render(err.Error(), http.StatusUnauthorized)
			return
		}
		s.mu.Lock()
		if ss := s.sessions[sessionID]; ss != nil {
			ss.Authenticated = true
			ss.Generation = s.Vault.Generation()
		}
		s.mu.Unlock()
		session.Authenticated = true
		session.Generation = s.Vault.Generation()
		s.activity()
	}

	code, err := s.oauth.ApproveAndIssueCode(clientID, redirectURI, challenge, resource, scope)
	if err != nil {
		render(err.Error(), http.StatusBadRequest)
		return
	}
	s.activity()
	target, _ := url.Parse(redirectURI)
	q := target.Query()
	q.Set("code", code)
	if state != "" {
		q.Set("state", state)
	}
	target.RawQuery = q.Encode()
	http.Redirect(w, r, target.String(), http.StatusFound)
}

func redirectOAuthError(w http.ResponseWriter, r *http.Request, redirectURI, state, errCode, errDesc string) {
	target, err := url.Parse(redirectURI)
	if err != nil {
		http.Error(w, fmt.Sprintf("%s: %s", errCode, errDesc), http.StatusBadRequest)
		return
	}
	q := target.Query()
	q.Set("error", errCode)
	if errDesc != "" {
		q.Set("error_description", errDesc)
	}
	if state != "" {
		q.Set("state", state)
	}
	target.RawQuery = q.Encode()
	http.Redirect(w, r, target.String(), http.StatusFound)
}

func (s *Server) serveFeishuWebhook(w http.ResponseWriter, r *http.Request) {
	if !method(w, r, http.MethodPost) {
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 256<<10))
	if err != nil {
		apiError(w, errors.New("读取回调内容失败"), http.StatusBadRequest)
		return
	}
	res := s.feishu.HandleWebhook(r.Header, raw, s.baseURL+"/#approvals", func(requestID string, accept bool) error {
		if err := s.Access.Decide(requestID, accept); err != nil {
			return err
		}
		s.activity()
		return nil
	})
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(res.Status)
	_ = json.NewEncoder(w).Encode(res.Body)
}
