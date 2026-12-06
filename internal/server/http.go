package server

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/shenjiecode/keyfolio/internal/access"
	"github.com/shenjiecode/keyfolio/internal/buildinfo"
	"github.com/shenjiecode/keyfolio/internal/notify/feishu"
	"github.com/shenjiecode/keyfolio/internal/platform"
	"github.com/shenjiecode/keyfolio/internal/vault"
)

type webSession struct {
	CSRF          string
	Authenticated bool
	Generation    uint64
	Expires       time.Time
}

type Server struct {
	Vault         *vault.Vault
	Access        *access.Service
	baseURL       string
	host          string
	isHTTPS       bool
	deviceDir     string
	clients       *clients
	oauth         *oauthStore
	feishu        *feishu.Notifier
	mu            sync.Mutex
	sessions      map[string]*webSession
	mcpHandlers   map[string]http.Handler
	static        fs.FS
	idle          *idleState
	maintenance   sync.Mutex
	groupMu       sync.Mutex
	noticeMu      sync.Mutex
	notice        string
	lockReason    string
	singleVaultID atomic.Value
	knownVault    atomic.Bool
}

func New(v *vault.Vault, dataDir, baseURL string, static fs.FS) (*Server, error) {
	dataDir, err := platform.Canonical(dataDir)
	if err != nil {
		return nil, err
	}
	if directory := v.Status().Directory; directory != "" {
		if err = platform.SeparateDirectories(directory, dataDir); err != nil {
			return nil, err
		}
	}
	c, err := newClients(dataDir)
	if err != nil {
		return nil, err
	}
	oa, err := newOAuthStore(dataDir)
	if err != nil {
		return nil, err
	}
	fsNotifier, err := feishu.New(dataDir)
	if err != nil {
		return nil, err
	}
	baseURL = strings.TrimRight(baseURL, "/")
	u, err := url.Parse(baseURL)
	if err != nil || u.Host == "" {
		return nil, errors.New("无效的服务访问地址")
	}
	idle, err := loadIdle(dataDir)
	if err != nil {
		return nil, err
	}
	s := &Server{
		Vault:       v,
		Access:      access.New(v, baseURL),
		baseURL:     baseURL,
		host:        u.Host,
		isHTTPS:     strings.EqualFold(u.Scheme, "https"),
		deviceDir:   dataDir,
		clients:     c,
		oauth:       oa,
		feishu:      fsNotifier,
		sessions:    map[string]*webSession{},
		mcpHandlers: map[string]http.Handler{},
		static:      static,
		idle:        idle,
	}
	s.Access.SetOnDecide(func(requestID, state string) {
		s.feishu.UpdateOutcome(requestID, state, s.baseURL+"/#approvals")
	})
	s.knownVault.Store(v.Status().Exists || rememberedLocation(v.Status().Directory, dataDir))
	if err = s.initSingleVault(); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Server) FeishuNotifier() *feishu.Notifier { return s.feishu }

func (s *Server) setNotice(msg string) {
	s.noticeMu.Lock()
	s.notice = msg
	s.noticeMu.Unlock()
}

func (s *Server) getNotice() string {
	s.noticeMu.Lock()
	defer s.noticeMu.Unlock()
	return s.notice
}

func (s *Server) setLockReason(msg string) {
	s.noticeMu.Lock()
	s.lockReason = msg
	s.noticeMu.Unlock()
}

func (s *Server) getLockReason() string {
	s.noticeMu.Lock()
	defer s.noticeMu.Unlock()
	return s.lockReason
}

func sameHost(reqHost, allowedHost string, isHTTPS bool) bool {
	a := strings.ToLower(strings.TrimSpace(reqHost))
	b := strings.ToLower(strings.TrimSpace(allowedHost))
	if a == b {
		return true
	}
	defaultPort := ":80"
	if isHTTPS {
		defaultPort = ":443"
	}
	return strings.TrimSuffix(a, defaultPort) == strings.TrimSuffix(b, defaultPort)
}

func (s *Server) unlockPassword(password string) error {
	if err := s.Vault.UnlockForVault(password, s.boundID()); err != nil {
		return err
	}
	b, err := s.Vault.Binding()
	if err == nil {
		err = s.bindID(b.VaultID)
	}
	if err != nil {
		s.Access.Lock()
		return err
	}
	s.setLockReason("")
	return nil
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "same-origin")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Security-Policy", contentSecurityPolicy(""))
	if !sameHost(r.Host, s.host, s.isHTTPS) {
		http.Error(w, "invalid host", http.StatusForbidden)
		return
	}

	s.ExpireIdle()

	// Protocol, OAuth discovery/token, MCP and Feishu webhook endpoints are invoked by
	// external clients/servers rather than same-origin browser XHR.
	switch r.URL.Path {
	case "/.well-known/oauth-protected-resource", "/.well-known/oauth-protected-resource/mcp":
		s.serveProtectedResourceMetadata(w, r)
		return
	case "/.well-known/oauth-authorization-server":
		s.serveAuthServerMetadata(w, r)
		return
	case "/oauth/register":
		s.serveOAuthRegister(w, r)
		return
	case "/oauth/token":
		s.serveOAuthToken(w, r)
		return
	case "/api/webhooks/feishu":
		s.serveFeishuWebhook(w, r)
		return
	case "/mcp":
		s.serveMCP(w, r)
		return
	case "/oauth/authorize":
		if r.Method == http.MethodPost {
			if origin := r.Header.Get("Origin"); origin != "" && !strings.EqualFold(origin, s.baseURL) {
				http.Error(w, "invalid origin", http.StatusForbidden)
				return
			}
		}
		s.serveOAuthAuthorize(w, r)
		return
	}

	if origin := r.Header.Get("Origin"); origin != "" && !strings.EqualFold(origin, s.baseURL) {
		http.Error(w, "invalid origin", http.StatusForbidden)
		return
	}
	if r.URL.Path != "/" && r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		http.Error(w, "cross-site request denied", http.StatusForbidden)
		return
	}

	if !strings.HasPrefix(r.URL.Path, "/api/") {
		if r.Method != "GET" && r.Method != "HEAD" {
			http.Error(w, "method not allowed", 405)
			return
		}
		if r.URL.Path == "/" || r.URL.Path == "/index.html" {
			if r.Method == "GET" {
				s.session(w, r, true)
			}
			s.servePage(w, r)
			return
		}
		http.FileServer(http.FS(s.static)).ServeHTTP(w, r)
		return
	}

	sessionID, session := s.session(w, r, r.Method == "GET" && r.URL.Path == "/api/state")
	if session == nil {
		apiError(w, errors.New("请先打开资料库网页"), http.StatusUnauthorized)
		return
	}
	if r.Method != "GET" {
		csrf := r.Header.Get("X-FolioChest-CSRF")
		if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") || subtle.ConstantTimeCompare([]byte(csrf), []byte(session.CSRF)) != 1 {
			apiError(w, errors.New("请求校验失败，请刷新网页"), 403)
			return
		}
	}
	if r.Method != "GET" && r.URL.Path != "/api/activity" && r.URL.Path != "/api/vault/lock" {
		if !s.maintenance.TryLock() {
			apiError(w, errors.New("另一个网页操作尚未完成，请稍后重试"), 409)
			return
		}
		defer s.maintenance.Unlock()
	}
	switch r.URL.Path {
	case "/api/state":
		if !method(w, r, "GET") {
			return
		}
		status := s.Vault.Status()
		if status.Exists {
			s.knownVault.Store(true)
		}
		authenticated := session.Authenticated && session.Generation == s.Vault.Generation() && status.Unlocked
		if !authenticated {
			status.Entries = 0
			status.Issues = []string{}
		}
		writeJSON(w, map[string]any{
			"vault":                status,
			"authenticated":        authenticated,
			"csrf":                 session.CSRF,
			"version":              buildinfo.Version,
			"configured":           s.hasBoundVault(),
			"public_url":           s.baseURL,
			"notice":               s.getNotice(),
			"lock_reason":          s.getLockReason(),
			"inactivity_lock_days": s.inactivityDays(),
		})
	case "/api/vault/create", "/api/vault/unlock":
		if !method(w, r, "POST") {
			return
		}
		var in struct {
			Password  string `json:"password"`
			Directory string `json:"directory"`
		}
		if !decode(w, r, &in) {
			return
		}
		var err error
		if r.URL.Path == "/api/vault/create" {
			if !s.Vault.Locked() && !s.authorized(session) {
				apiError(w, vault.ErrLocked, 401)
				return
			}
			err = s.createVault(in.Directory, in.Password, session)
		} else {
			err = s.unlockPassword(in.Password)
		}
		if err != nil {
			apiError(w, err, 400)
			return
		}
		s.promoteSession(w, sessionID)
		s.setNotice("")
		s.activity()
		writeJSON(w, map[string]bool{"ok": true})
	case "/api/vault/restore":
		if !s.Vault.Locked() && !s.authorized(session) {
			apiError(w, vault.ErrLocked, 401)
			return
		}
		s.restoreBackup(w, r)
	case "/api/vault/migrate":
		if !s.authorized(session) {
			apiError(w, vault.ErrLocked, 401)
			return
		}
		s.migrateVault(w, r)
	case "/api/vault/select":
		s.selectVault(w, r, sessionID, session)
	default:
		if !s.authorized(session) {
			apiError(w, vault.ErrLocked, 401)
			return
		}
		s.serveAuthenticated(w, r)
	}
}

func (s *Server) authorized(session *webSession) bool {
	return session.Authenticated && session.Generation == s.Vault.Generation() && !s.Vault.Locked()
}

const (
	unauthSessionTTL = 15 * time.Minute
	authSessionTTL   = 30 * 24 * time.Hour
)

func (s *Server) setSessionCookie(w http.ResponseWriter, id string, ttl time.Duration) {
	http.SetCookie(w, &http.Cookie{
		Name:     "kf_session",
		Value:    id,
		Path:     "/",
		HttpOnly: true,
		Secure:   s.isHTTPS,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int(ttl.Seconds()),
	})
}

func (s *Server) promoteSession(w http.ResponseWriter, sessionID string) {
	now := time.Now()
	s.mu.Lock()
	if ss := s.sessions[sessionID]; ss != nil {
		ss.Authenticated = true
		ss.Generation = s.Vault.Generation()
		ss.Expires = now.Add(authSessionTTL)
	}
	s.mu.Unlock()
	s.setSessionCookie(w, sessionID, authSessionTTL)
}

func (s *Server) session(w http.ResponseWriter, r *http.Request, create bool) (string, *webSession) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	for id, ss := range s.sessions {
		if now.After(ss.Expires) || now.Round(0).After(ss.Expires.Round(0)) {
			delete(s.sessions, id)
		}
	}
	if cookie, err := r.Cookie("kf_session"); err == nil {
		if ss, ok := s.sessions[cookie.Value]; ok {
			copySession := *ss
			return cookie.Value, &copySession
		}
	}
	if !create {
		return "", nil
	}
	// Evict the oldest unauthenticated session so public scanners cannot exhaust the table.
	if len(s.sessions) >= 64 {
		gen := s.Vault.Generation()
		var oldestID string
		var oldestExp time.Time
		for id, ss := range s.sessions {
			if ss.Authenticated && ss.Generation == gen && !s.Vault.Locked() {
				continue
			}
			if oldestID == "" || ss.Expires.Before(oldestExp) {
				oldestID = id
				oldestExp = ss.Expires
			}
		}
		if oldestID != "" {
			delete(s.sessions, oldestID)
		} else {
			return "", nil
		}
	}
	id := access.ID()
	ss := &webSession{CSRF: access.ID(), Expires: now.Add(unauthSessionTTL)}
	s.sessions[id] = ss
	s.setSessionCookie(w, id, unauthSessionTTL)
	copySession := *ss
	return id, &copySession
}

func (s *Server) serveAuthenticated(w http.ResponseWriter, r *http.Request) {
	if s.serveGroups(w, r) {
		if r.Method != "GET" {
			s.activity()
		}
		return
	}
	if s.serveMaintenance(w, r) {
		return
	}
	switch r.URL.Path {
	case "/api/vault/lock":
		if !method(w, r, "POST") {
			return
		}
		s.Access.Lock()
		s.setLockReason("")
		writeJSON(w, map[string]bool{"ok": true})
	case "/api/entries":
		if !method(w, r, "GET") {
			return
		}
		query := r.URL.Query()
		options := vault.ListOptions{Query: query.Get("q")}
		switch query.Get("scope") {
		case "trash":
			options.Scope = vault.ListTrash
		case "body":
			options.Scope = vault.ListBody
		}
		if query.Has("group") {
			group := query.Get("group")
			options.Group = &group
		}
		out, err := s.Vault.List(options)
		if err != nil {
			apiError(w, err, 409)
			return
		}
		writeJSON(w, out)
	case "/api/entry":
		if !method(w, r, "GET") {
			return
		}
		out, err := s.Vault.Get(r.URL.Query().Get("key"))
		if err != nil {
			apiError(w, err, 409)
			return
		}
		writeJSON(w, out)
	case "/api/entries/save":
		if !method(w, r, "POST") {
			return
		}
		var in struct {
			Changes []vault.Change `json:"changes"`
		}
		if !decode(w, r, &in) {
			return
		}
		out, err := s.Vault.Commit(in.Changes, true, true)
		if err != nil {
			apiError(w, err, 409)
			return
		}
		s.activity()
		writeJSON(w, out)
	case "/api/approvals":
		if !method(w, r, "GET") {
			return
		}
		writeJSON(w, s.Access.Pending())
	case "/api/approvals/decide":
		if !method(w, r, "POST") {
			return
		}
		var in struct {
			ID     string `json:"id"`
			Accept bool   `json:"accept"`
		}
		if !decode(w, r, &in) {
			return
		}
		if err := s.Access.Decide(in.ID, in.Accept); err != nil {
			apiError(w, err, 409)
			return
		}
		s.activity()
		writeJSON(w, map[string]bool{"ok": true})
	case "/api/clients":
		if !method(w, r, "GET") {
			return
		}
		writeJSON(w, s.clients.All())
	case "/api/clients/create":
		if !method(w, r, "POST") {
			return
		}
		var in struct {
			Name string `json:"name"`
		}
		if !decode(w, r, &in) {
			return
		}
		client, token, err := s.clients.Add(in.Name)
		if err != nil {
			apiError(w, err, 400)
			return
		}
		s.activity()
		writeJSON(w, map[string]any{"client": client, "token": token, "url": s.baseURL + "/mcp"})
	case "/api/clients/revoke":
		if !method(w, r, "POST") {
			return
		}
		var in struct {
			ID string `json:"id"`
		}
		if !decode(w, r, &in) {
			return
		}
		if err := s.clients.Delete(in.ID); err != nil {
			apiError(w, err, 500)
			return
		}
		s.Access.RevokeClient(in.ID)
		s.mu.Lock()
		delete(s.mcpHandlers, in.ID)
		s.mu.Unlock()
		s.activity()
		writeJSON(w, map[string]bool{"ok": true})
	case "/api/oauth/clients":
		if !method(w, r, "GET") {
			return
		}
		writeJSON(w, s.oauth.ListClients())
	case "/api/oauth/clients/revoke":
		if !method(w, r, "POST") {
			return
		}
		var in struct {
			ID string `json:"id"`
		}
		if !decode(w, r, &in) {
			return
		}
		if err := s.oauth.RevokeClient(in.ID); err != nil {
			apiError(w, err, 500)
			return
		}
		cid := "oauth-" + in.ID
		s.Access.RevokeClient(cid)
		s.mu.Lock()
		delete(s.mcpHandlers, cid)
		s.mu.Unlock()
		s.activity()
		writeJSON(w, map[string]bool{"ok": true})
	case "/api/feishu/settings":
		if r.Method == http.MethodGet {
			writeJSON(w, s.feishu.Public(s.baseURL+"/api/webhooks/feishu"))
			return
		}
		if !method(w, r, http.MethodPost) {
			return
		}
		var in feishu.UpdateConfig
		if !decode(w, r, &in) {
			return
		}
		if err := s.feishu.Save(in); err != nil {
			apiError(w, err, 400)
			return
		}
		s.activity()
		writeJSON(w, s.feishu.Public(s.baseURL+"/api/webhooks/feishu"))
	case "/api/feishu/test":
		if !method(w, r, http.MethodPost) {
			return
		}
		if err := s.feishu.SendTest(r.Context(), s.baseURL+"/#approvals"); err != nil {
			apiError(w, err, 400)
			return
		}
		s.activity()
		writeJSON(w, map[string]bool{"ok": true})
	default:
		apiError(w, errors.New("接口不存在"), 404)
	}
}

func method(w http.ResponseWriter, r *http.Request, want string) bool {
	if r.Method != want {
		w.Header().Set("Allow", want)
		apiError(w, errors.New("不支持此请求方法"), 405)
		return false
	}
	return true
}
func decode(w http.ResponseWriter, r *http.Request, dst any) bool {
	return decodeLimit(w, r, dst, vault.MaxFileBytes)
}
func decodeLimit(w http.ResponseWriter, r *http.Request, dst any, limit int64) bool {
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	if err := d.Decode(dst); err != nil {
		apiError(w, errors.New("请求格式不正确或内容过大"), 400)
		return false
	}
	if err := d.Decode(new(any)); err != io.EOF {
		apiError(w, errors.New("请求包含额外内容"), 400)
		return false
	}
	return true
}
func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(v)
}
func apiError(w http.ResponseWriter, err error, status int) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
}
