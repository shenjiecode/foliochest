package feishu

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/shenjiecode/keyfolio/internal/access"
	"github.com/shenjiecode/keyfolio/internal/fsutil"
	"github.com/shenjiecode/keyfolio/internal/vault"
)

const DefaultBaseURL = "https://open.feishu.cn"

type Config struct {
	Enabled           bool   `json:"enabled"`
	AppID             string `json:"app_id"`
	AppSecret         string `json:"app_secret,omitempty"`
	ReceiveIDType     string `json:"receive_id_type"` // "open_id" or "chat_id"
	ReceiveID         string `json:"receive_id"`
	VerificationToken string `json:"verification_token,omitempty"`
	EncryptKey        string `json:"encrypt_key,omitempty"`
	BaseURL           string `json:"base_url,omitempty"`
}

// PublicConfig masks secret fields for GET responses to the browser.
type PublicConfig struct {
	Enabled              bool   `json:"enabled"`
	AppID                string `json:"app_id"`
	AppSecretSet         bool   `json:"app_secret_set"`
	ReceiveIDType        string `json:"receive_id_type"`
	ReceiveID            string `json:"receive_id"`
	VerificationTokenSet bool   `json:"verification_token_set"`
	EncryptKeySet        bool   `json:"encrypt_key_set"`
	BaseURL              string `json:"base_url"`
	CallbackURL          string `json:"callback_url"`
}

type UpdateConfig struct {
	Enabled           bool    `json:"enabled"`
	AppID             string  `json:"app_id"`
	AppSecret         *string `json:"app_secret,omitempty"`
	ReceiveIDType     string  `json:"receive_id_type"`
	ReceiveID         string  `json:"receive_id"`
	VerificationToken *string `json:"verification_token,omitempty"`
	EncryptKey        *string `json:"encrypt_key,omitempty"`
	BaseURL           string  `json:"base_url,omitempty"`
}

type sentCard struct {
	messageID string
	pending   access.Pending
}

type Notifier struct {
	mu           sync.Mutex
	path         string
	cfg          Config
	hmacKey      []byte
	httpClient   *http.Client
	token        string
	tokenExpires time.Time
	messages     map[string]sentCard
}

func New(dataDir string) (*Notifier, error) {
	if err := os.MkdirAll(dataDir, 0700); err != nil {
		return nil, err
	}
	hmacKey := make([]byte, 32)
	if _, err := rand.Read(hmacKey); err != nil {
		return nil, err
	}
	n := &Notifier{
		path:       filepath.Join(dataDir, "feishu.json"),
		cfg:        Config{ReceiveIDType: "open_id", BaseURL: DefaultBaseURL},
		hmacKey:    hmacKey,
		httpClient: &http.Client{Timeout: 15 * time.Second},
		messages:   map[string]sentCard{},
	}
	raw, err := fsutil.ReadBounded(n.path, 64<<10)
	if os.IsNotExist(err) {
		return n, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(raw, &n.cfg); err != nil {
		return nil, errors.New("飞书配置文件 feishu.json 损坏，请备份后检查")
	}
	if n.cfg.ReceiveIDType == "" {
		n.cfg.ReceiveIDType = "open_id"
	}
	if n.cfg.BaseURL == "" {
		n.cfg.BaseURL = DefaultBaseURL
	}
	return n, nil
}

func (n *Notifier) SetHTTPClient(c *http.Client) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if c != nil {
		n.httpClient = c
	}
}

func (n *Notifier) Enabled() bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.cfg.Enabled && n.cfg.AppID != "" && n.cfg.AppSecret != "" && n.cfg.ReceiveID != ""
}

func (n *Notifier) Public(callbackURL string) PublicConfig {
	n.mu.Lock()
	defer n.mu.Unlock()
	base := n.cfg.BaseURL
	if base == "" {
		base = DefaultBaseURL
	}
	recvType := n.cfg.ReceiveIDType
	if recvType == "" {
		recvType = "open_id"
	}
	return PublicConfig{
		Enabled:              n.cfg.Enabled,
		AppID:                n.cfg.AppID,
		AppSecretSet:         n.cfg.AppSecret != "",
		ReceiveIDType:        recvType,
		ReceiveID:            n.cfg.ReceiveID,
		VerificationTokenSet: n.cfg.VerificationToken != "",
		EncryptKeySet:        n.cfg.EncryptKey != "",
		BaseURL:              base,
		CallbackURL:          callbackURL,
	}
}

func (n *Notifier) Save(in UpdateConfig) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	next := n.cfg
	next.Enabled = in.Enabled
	next.AppID = strings.TrimSpace(in.AppID)
	if in.AppSecret != nil {
		next.AppSecret = strings.TrimSpace(*in.AppSecret)
	}
	next.ReceiveIDType = strings.TrimSpace(in.ReceiveIDType)
	if next.ReceiveIDType == "" {
		next.ReceiveIDType = "open_id"
	}
	if next.ReceiveIDType != "open_id" && next.ReceiveIDType != "chat_id" && next.ReceiveIDType != "user_id" && next.ReceiveIDType != "union_id" {
		return errors.New("不支持的接收者类型，仅支持 open_id、chat_id、user_id 或 union_id")
	}
	next.ReceiveID = strings.TrimSpace(in.ReceiveID)
	if in.VerificationToken != nil {
		next.VerificationToken = strings.TrimSpace(*in.VerificationToken)
	}
	if in.EncryptKey != nil {
		next.EncryptKey = strings.TrimSpace(*in.EncryptKey)
	}
	next.BaseURL = strings.TrimRight(strings.TrimSpace(in.BaseURL), "/")
	if next.BaseURL == "" {
		next.BaseURL = DefaultBaseURL
	}
	u, err := url.Parse(next.BaseURL)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return errors.New("飞书接口地址格式无效")
	}
	if next.Enabled {
		if next.AppID == "" || next.AppSecret == "" || next.ReceiveID == "" {
			return errors.New("启用飞书审批需要填写 App ID、App Secret 和接收者 ID")
		}
		if next.VerificationToken == "" && next.EncryptKey == "" {
			return errors.New("启用飞书审批至少需要配置 Verification Token 或 Encrypt Key 以校验回调来源")
		}
	}
	raw, err := json.MarshalIndent(next, "", "  ")
	if err != nil {
		return err
	}
	if err := fsutil.WriteFile(n.path, raw); err != nil {
		return err
	}
	if next.AppID != n.cfg.AppID || next.AppSecret != n.cfg.AppSecret || next.BaseURL != n.cfg.BaseURL {
		n.token = ""
		n.tokenExpires = time.Time{}
	}
	n.cfg = next
	return nil
}

func (n *Notifier) signAction(requestID, decision string) string {
	mac := hmac.New(sha256.New, n.hmacKey)
	mac.Write([]byte(requestID + "\x00" + decision))
	return hex.EncodeToString(mac.Sum(nil))
}

func (n *Notifier) verifyAction(requestID, decision, sig string) bool {
	want := n.signAction(requestID, decision)
	return subtle.ConstantTimeCompare([]byte(want), []byte(sig)) == 1
}

func (n *Notifier) tenantToken(ctx context.Context) (string, Config, error) {
	n.mu.Lock()
	cfg := n.cfg
	client := n.httpClient
	if n.token != "" && time.Now().Add(2*time.Minute).Before(n.tokenExpires) {
		tok := n.token
		n.mu.Unlock()
		return tok, cfg, nil
	}
	n.mu.Unlock()

	if cfg.AppID == "" || cfg.AppSecret == "" {
		return "", cfg, errors.New("飞书 App ID 或 App Secret 未配置")
	}
	body, _ := json.Marshal(map[string]string{
		"app_id":     cfg.AppID,
		"app_secret": cfg.AppSecret,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.BaseURL+"/open-apis/auth/v3/tenant_access_token/internal", bytes.NewReader(body))
	if err != nil {
		return "", cfg, err
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	resp, err := client.Do(req)
	if err != nil {
		return "", cfg, fmt.Errorf("连接飞书认证接口失败: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return "", cfg, err
	}
	var out struct {
		Code              int    `json:"code"`
		Msg               string `json:"msg"`
		TenantAccessToken string `json:"tenant_access_token"`
		Expire            int    `json:"expire"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return "", cfg, fmt.Errorf("解析飞书认证响应失败: %w", err)
	}
	if out.Code != 0 || out.TenantAccessToken == "" {
		return "", cfg, fmt.Errorf("获取飞书令牌失败（code=%d）: %s", out.Code, out.Msg)
	}
	ttl := time.Duration(out.Expire) * time.Second
	if ttl <= 0 {
		ttl = time.Hour
	}
	n.mu.Lock()
	n.token = out.TenantAccessToken
	n.tokenExpires = time.Now().Add(ttl)
	n.mu.Unlock()
	return out.TenantAccessToken, cfg, nil
}

func (n *Notifier) sendCard(ctx context.Context, card map[string]any) (string, error) {
	token, cfg, err := n.tenantToken(ctx)
	if err != nil {
		return "", err
	}
	if cfg.ReceiveID == "" {
		return "", errors.New("未配置飞书接收者 ID")
	}
	cardJSON, err := json.Marshal(card)
	if err != nil {
		return "", err
	}
	payload, _ := json.Marshal(map[string]string{
		"receive_id": cfg.ReceiveID,
		"msg_type":   "interactive",
		"content":    string(cardJSON),
	})
	endpoint := cfg.BaseURL + "/open-apis/im/v1/messages?receive_id_type=" + url.QueryEscape(cfg.ReceiveIDType)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	n.mu.Lock()
	client := n.httpClient
	n.mu.Unlock()
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("发送飞书卡片失败: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return "", err
	}
	var out struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
		Data struct {
			MessageID string `json:"message_id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return "", fmt.Errorf("解析飞书发送响应失败: %w", err)
	}
	if out.Code != 0 {
		return "", fmt.Errorf("飞书发送卡片失败（code=%d）: %s", out.Code, out.Msg)
	}
	return out.Data.MessageID, nil
}

func (n *Notifier) patchCard(ctx context.Context, messageID string, card map[string]any) error {
	if messageID == "" {
		return nil
	}
	token, cfg, err := n.tenantToken(ctx)
	if err != nil {
		return err
	}
	cardJSON, err := json.Marshal(card)
	if err != nil {
		return err
	}
	payload, _ := json.Marshal(map[string]string{
		"content": string(cardJSON),
	})
	endpoint := cfg.BaseURL + "/open-apis/im/v1/messages/" + url.PathEscape(messageID)
	req, err := http.NewRequestWithContext(ctx, http.MethodPatch, endpoint, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	n.mu.Lock()
	client := n.httpClient
	n.mu.Unlock()
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	return nil
}

// SendApproval pushes an interactive approval card for a pending MCP request.
func (n *Notifier) SendApproval(ctx context.Context, p access.Pending, approvalURL string) error {
	if !n.Enabled() {
		return errors.New("飞书审批未启用")
	}
	card := n.buildApprovalCard(p, approvalURL, "pending")
	msgID, err := n.sendCard(ctx, card)
	if err != nil {
		return err
	}
	n.mu.Lock()
	if len(n.messages) >= 128 {
		for k := range n.messages {
			delete(n.messages, k)
			if len(n.messages) < 96 {
				break
			}
		}
	}
	n.messages[p.ID] = sentCard{messageID: msgID, pending: p}
	n.mu.Unlock()
	return nil
}

// UpdateOutcome asynchronously updates an existing Feishu card when decided elsewhere or expired.
func (n *Notifier) UpdateOutcome(requestID, state, approvalURL string) {
	n.mu.Lock()
	entry, ok := n.messages[requestID]
	if ok {
		delete(n.messages, requestID)
	}
	n.mu.Unlock()
	if !ok || entry.messageID == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = n.patchCard(ctx, entry.messageID, n.buildApprovalCard(entry.pending, approvalURL, state))
}

// SendTest sends a verification card so the admin can confirm Feishu connectivity.
func (n *Notifier) SendTest(ctx context.Context, approvalURL string) error {
	card := map[string]any{
		"config": map[string]any{"wide_screen_mode": true},
		"header": map[string]any{
			"template": "indigo",
			"title":    map[string]string{"tag": "plain_text", "content": "资料匣 · 飞书审批连通性测试"},
		},
		"elements": []any{
			map[string]any{
				"tag":     "markdown",
				"content": "飞书机器人配置成功！后续敏感条目的读取、修改、新建草稿与删除申请将通过互动卡片发送至此，点击按钮即可直接放行或拒绝。",
			},
			map[string]any{
				"tag": "action",
				"actions": []any{
					map[string]any{
						"tag":  "button",
						"type": "default",
						"text": map[string]string{"tag": "plain_text", "content": "打开资料匣网页"},
						"url":  approvalURL,
					},
				},
			},
		},
	}
	_, err := n.sendCard(ctx, card)
	return err
}

func truncate(s string, maxRunes int) string {
	s = strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n"))
	if utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	r := []rune(s)
	return string(r[:maxRunes]) + "…"
}

func escapeMD(s string) string {
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	return strings.TrimSpace(s)
}

func (n *Notifier) buildApprovalCard(p access.Pending, approvalURL, status string) map[string]any {
	title, template := "资料匣 · 授权审批", "blue"
	switch p.Operation {
	case "read":
		title, template = "资料匣 · 读取授权", "blue"
	case "replace":
		title, template = "资料匣 · 修改授权", "orange"
	case "create":
		title, template = "资料匣 · 新建草稿审批", "green"
	case "delete":
		title, template = "资料匣 · 删除申请审批", "red"
	}
	if status != "pending" {
		template = "grey"
	}

	var b strings.Builder
	fmt.Fprintf(&b, "**发起客户端**：%s\n", escapeMD(p.ClientName))
	switch p.Operation {
	case "read":
		fmt.Fprintf(&b, "**请求读取 %d 项资料**：\n", len(p.Reads))
		for _, r := range p.Reads {
			scope := describeReadScope(r)
			fmt.Fprintf(&b, "- `%s`：%s\n", escapeMD(r.Key), scope)
		}
	case "replace":
		fmt.Fprintf(&b, "**请求修改 %d 项资料**：\n", len(p.Changes))
		for _, c := range p.Changes {
			fmt.Fprintf(&b, "- `%s`：%s\n", escapeMD(c.Key), describeChange(c))
		}
	case "create":
		fmt.Fprintf(&b, "**提交 %d 项新建草稿**（批准后默认读取/修改均需授权）：\n", len(p.Creates))
		for _, c := range p.Creates {
			groupLabel := "未分组"
			if c.Group != "" {
				groupLabel = escapeMD(c.Group)
				if slices.Contains(p.NewGroups, c.Group) {
					groupLabel += "（新分组）"
				}
			}
			fmt.Fprintf(&b, "- `%s`（分组：%s）\n  描述：%s\n", escapeMD(c.Key), groupLabel, escapeMD(truncate(c.Description, 120)))
			if c.Value != "" {
				fmt.Fprintf(&b, "  正文摘要：%s（%d 字节）\n", escapeMD(truncate(c.Value, 120)), len(c.Value))
			}
			if len(c.Attachments) > 0 {
				fmt.Fprintf(&b, "  附件：%d 个\n", len(c.Attachments))
			}
		}
	case "delete":
		fmt.Fprintf(&b, "**申请删除 %d 项资料**（批准后移入回收站，可在网页恢复）：\n", len(p.Deletes))
		for _, d := range p.Deletes {
			fmt.Fprintf(&b, "- `%s`\n", escapeMD(d.Key))
		}
	}
	if !p.ExpiresAt.IsZero() {
		fmt.Fprintf(&b, "\n有效至：%s（仅本次生效）", p.ExpiresAt.Local().Format("15:04:05"))
	}

	elements := []any{
		map[string]any{"tag": "markdown", "content": b.String()},
	}
	switch status {
	case "pending":
		elements = append(elements, map[string]any{
			"tag": "action",
			"actions": []any{
				map[string]any{
					"tag":  "button",
					"type": "primary",
					"text": map[string]string{"tag": "plain_text", "content": "批准"},
					"value": map[string]string{
						"request_id": p.ID,
						"decision":   "approve",
						"sig":        n.signAction(p.ID, "approve"),
					},
				},
				map[string]any{
					"tag":  "button",
					"type": "danger",
					"text": map[string]string{"tag": "plain_text", "content": "拒绝"},
					"value": map[string]string{
						"request_id": p.ID,
						"decision":   "deny",
						"sig":        n.signAction(p.ID, "deny"),
					},
				},
				map[string]any{
					"tag":  "button",
					"type": "default",
					"text": map[string]string{"tag": "plain_text", "content": "网页查看详情"},
					"url":  approvalURL,
				},
			},
		})
	case "complete", "consumed":
		elements = append(elements, map[string]any{
			"tag":     "markdown",
			"content": "✅ **已批准本次操作**",
		})
	case "denied":
		elements = append(elements, map[string]any{
			"tag":     "markdown",
			"content": "❌ **已拒绝本次操作**",
		})
	case "failed":
		elements = append(elements, map[string]any{
			"tag":     "markdown",
			"content": "⚠️ **批准后执行失败**（可能版本已变化）",
		})
	default:
		elements = append(elements, map[string]any{
			"tag":     "markdown",
			"content": "⏱️ **请求已过期或已取消**",
		})
	}

	return map[string]any{
		"config": map[string]any{"wide_screen_mode": true, "update_multi": true},
		"header": map[string]any{
			"template": template,
			"title":    map[string]string{"tag": "plain_text", "content": title},
		},
		"elements": elements,
	}
}

func describeReadScope(r vault.ReadSpec) string {
	var parts []string
	if r.IncludeValue {
		parts = append(parts, "正文")
	}
	if r.AllAttachments {
		parts = append(parts, "全部附件")
	} else if len(r.Attachments) > 0 {
		parts = append(parts, fmt.Sprintf("附件 %d 个（%s）", len(r.Attachments), escapeMD(strings.Join(r.Attachments, "、"))))
	}
	if len(parts) == 0 {
		return "仅元数据"
	}
	return strings.Join(parts, "；")
}

func describeChange(c vault.Change) string {
	var parts []string
	if c.Value != nil {
		if *c.Value == "" {
			parts = append(parts, "清空正文")
		} else {
			parts = append(parts, fmt.Sprintf("更新正文（%d 字节）", len(*c.Value)))
		}
	}
	if c.Description != nil {
		parts = append(parts, "更新描述")
	}
	if c.Format != nil {
		parts = append(parts, "格式→"+escapeMD(*c.Format))
	}
	if c.Attachments != nil {
		parts = append(parts, fmt.Sprintf("替换附件（%d 个）", len(*c.Attachments)))
	}
	if len(parts) == 0 {
		return "更新元数据"
	}
	return strings.Join(parts, "；")
}

// Decrypt Feishu AES-256-CBC payload using SHA256(encryptKey).
func decryptPayload(encryptKey, encoded string) ([]byte, error) {
	cipherBytes, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return nil, errors.New("密文解码失败")
	}
	if len(cipherBytes) < aes.BlockSize*2 || len(cipherBytes)%aes.BlockSize != 0 {
		return nil, errors.New("密文长度无效")
	}
	key := sha256.Sum256([]byte(encryptKey))
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, err
	}
	iv := cipherBytes[:aes.BlockSize]
	body := make([]byte, len(cipherBytes)-aes.BlockSize)
	cipher.NewCBCDecrypter(block, iv).CryptBlocks(body, cipherBytes[aes.BlockSize:])
	pad := int(body[len(body)-1])
	if pad == 0 || pad > aes.BlockSize || pad > len(body) {
		return nil, errors.New("密文填充无效")
	}
	for _, b := range body[len(body)-pad:] {
		if int(b) != pad {
			return nil, errors.New("密文填充校验失败")
		}
	}
	return body[:len(body)-pad], nil
}

func verifySignature(headers http.Header, encryptKey string, rawBody []byte) bool {
	sig := headers.Get("X-Lark-Signature")
	ts := headers.Get("X-Lark-Request-Timestamp")
	nonce := headers.Get("X-Lark-Request-Nonce")
	if sig == "" {
		// Card v1 callbacks may omit X-Lark-Signature when unencrypted; caller verifies token/encrypt.
		return true
	}
	sum := sha256.Sum256([]byte(ts + nonce + encryptKey + string(rawBody)))
	want := hex.EncodeToString(sum[:])
	return subtle.ConstantTimeCompare([]byte(want), []byte(sig)) == 1
}

type WebhookResult struct {
	Status int
	Body   any
}

// HandleWebhook processes Feishu URL verification and v1/v2 interactive card callbacks.
func (n *Notifier) HandleWebhook(headers http.Header, rawBody []byte, approvalURL string, decide func(requestID string, accept bool) error) WebhookResult {
	n.mu.Lock()
	cfg := n.cfg
	n.mu.Unlock()

	if cfg.VerificationToken == "" && cfg.EncryptKey == "" {
		return WebhookResult{Status: http.StatusForbidden, Body: map[string]string{"error": "feishu webhook not configured"}}
	}

	payloadBytes := rawBody
	var envelope struct {
		Encrypt string `json:"encrypt"`
	}
	if err := json.Unmarshal(rawBody, &envelope); err != nil {
		return WebhookResult{Status: http.StatusBadRequest, Body: map[string]string{"error": "invalid json"}}
	}
	if envelope.Encrypt != "" {
		if cfg.EncryptKey == "" {
			return WebhookResult{Status: http.StatusForbidden, Body: map[string]string{"error": "encrypt key not configured"}}
		}
		if !verifySignature(headers, cfg.EncryptKey, rawBody) {
			return WebhookResult{Status: http.StatusForbidden, Body: map[string]string{"error": "invalid signature"}}
		}
		plain, err := decryptPayload(cfg.EncryptKey, envelope.Encrypt)
		if err != nil {
			return WebhookResult{Status: http.StatusForbidden, Body: map[string]string{"error": "decrypt failed"}}
		}
		payloadBytes = plain
	} else if cfg.EncryptKey != "" {
		return WebhookResult{Status: http.StatusForbidden, Body: map[string]string{"error": "encrypted payload required"}}
	}

	var parsed struct {
		Schema    string `json:"schema"`
		Type      string `json:"type"`
		Token     string `json:"token"`
		Challenge string `json:"challenge"`
		Header    struct {
			EventType string `json:"event_type"`
			Token     string `json:"token"`
		} `json:"header"`
		Action struct {
			Value map[string]any `json:"value"`
		} `json:"action"`
		Event struct {
			Action struct {
				Value map[string]any `json:"value"`
			} `json:"action"`
		} `json:"event"`
	}
	if err := json.Unmarshal(payloadBytes, &parsed); err != nil {
		return WebhookResult{Status: http.StatusBadRequest, Body: map[string]string{"error": "invalid payload"}}
	}

	checkToken := func(got string) bool {
		if cfg.VerificationToken == "" {
			return true
		}
		return subtle.ConstantTimeCompare([]byte(cfg.VerificationToken), []byte(got)) == 1
	}

	// 1. URL Verification challenge
	if parsed.Type == "url_verification" {
		if !checkToken(parsed.Token) {
			return WebhookResult{Status: http.StatusForbidden, Body: map[string]string{"error": "invalid token"}}
		}
		return WebhookResult{Status: http.StatusOK, Body: map[string]string{"challenge": parsed.Challenge}}
	}

	// 2. Card Action Callback (v2 or v1)
	isV2 := parsed.Schema == "2.0"
	var values map[string]any
	if isV2 {
		if !checkToken(parsed.Header.Token) {
			return WebhookResult{Status: http.StatusForbidden, Body: map[string]string{"error": "invalid token"}}
		}
		if parsed.Header.EventType != "card.action.trigger" {
			return WebhookResult{Status: http.StatusOK, Body: map[string]any{}}
		}
		values = parsed.Event.Action.Value
	} else {
		if !checkToken(parsed.Token) {
			return WebhookResult{Status: http.StatusForbidden, Body: map[string]string{"error": "invalid token"}}
		}
		values = parsed.Action.Value
	}

	reqID, _ := values["request_id"].(string)
	decision, _ := values["decision"].(string)
	sig, _ := values["sig"].(string)
	if reqID == "" || (decision != "approve" && decision != "deny") || !n.verifyAction(reqID, decision, sig) {
		return WebhookResult{Status: http.StatusForbidden, Body: map[string]string{"error": "invalid action signature"}}
	}

	accept := decision == "approve"
	err := decide(reqID, accept)

	n.mu.Lock()
	entry, hasEntry := n.messages[reqID]
	delete(n.messages, reqID)
	n.mu.Unlock()

	outcome := "complete"
	toastType := "success"
	toastMsg := "已批准本次操作"
	if !accept {
		outcome = "denied"
		toastType = "info"
		toastMsg = "已拒绝本次操作"
	}
	if err != nil {
		outcome = "expired"
		toastType = "warning"
		toastMsg = err.Error()
	}

	var updatedCard map[string]any
	if hasEntry {
		updatedCard = n.buildApprovalCard(entry.pending, approvalURL, outcome)
	} else {
		updatedCard = map[string]any{
			"config": map[string]any{"wide_screen_mode": true},
			"header": map[string]any{
				"template": "grey",
				"title":    map[string]string{"tag": "plain_text", "content": "资料匣 · 审批已处理"},
			},
			"elements": []any{
				map[string]any{"tag": "markdown", "content": toastMsg},
			},
		}
	}

	if isV2 {
		return WebhookResult{
			Status: http.StatusOK,
			Body: map[string]any{
				"toast": map[string]string{"type": toastType, "content": toastMsg},
				"card":  map[string]any{"type": "raw", "data": updatedCard},
			},
		}
	}
	return WebhookResult{Status: http.StatusOK, Body: updatedCard}
}
