package feishu

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/shenjiecode/keyfolio/internal/access"
	"github.com/shenjiecode/keyfolio/internal/vault"
)

func encryptForTest(t *testing.T, keyStr string, plain []byte) string {
	t.Helper()
	key := sha256.Sum256([]byte(keyStr))
	block, err := aes.NewCipher(key[:])
	if err != nil {
		t.Fatal(err)
	}
	pad := aes.BlockSize - (len(plain) % aes.BlockSize)
	padded := append(append([]byte{}, plain...), bytes.Repeat([]byte{byte(pad)}, pad)...)
	iv := bytes.Repeat([]byte{0x11}, aes.BlockSize)
	out := make([]byte, aes.BlockSize+len(padded))
	copy(out[:aes.BlockSize], iv)
	cipher.NewCBCEncrypter(block, iv).CryptBlocks(out[aes.BlockSize:], padded)
	return base64.StdEncoding.EncodeToString(out)
}

func TestFeishuSendAndCallbackV2Encrypted(t *testing.T) {
	var sentContent string
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/open-apis/auth/v3/tenant_access_token/internal":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "tenant_access_token": "t-123", "expire": 3600})
		case "/open-apis/im/v1/messages":
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			sentContent = body["content"]
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]string{"message_id": "om_1"}})
		default:
			w.WriteHeader(404)
		}
	}))
	defer mock.Close()

	n, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	secret := "app-secret"
	vtok := "verify-tok"
	ekey := "enc-key-123"
	if err := n.Save(UpdateConfig{
		Enabled:           true,
		AppID:             "cli_abc",
		AppSecret:         &secret,
		ReceiveIDType:     "open_id",
		ReceiveID:         "ou_user1",
		VerificationToken: &vtok,
		EncryptKey:        &ekey,
		BaseURL:           mock.URL,
	}); err != nil {
		t.Fatal(err)
	}

	p := access.Pending{
		ID:         "req-1",
		ClientName: "Gemini",
		Operation:  "create",
		Creates:    []vault.CreateEntry{{Key: "note/a", Description: "hello", Group: "新组", Value: "body"}},
		NewGroups:  []string{"新组"},
		ExpiresAt:  time.Now().Add(5 * time.Minute),
	}
	if err := n.SendApproval(context.Background(), p, "https://vault.example.com/#approvals"); err != nil {
		t.Fatalf("SendApproval failed: %v", err)
	}
	if sentContent == "" {
		t.Fatal("expected sent card JSON")
	}

	// Parse action button value from sent card
	var card struct {
		Elements []struct {
			Actions []struct {
				Value map[string]any `json:"value"`
			} `json:"actions"`
		} `json:"elements"`
	}
	if err := json.Unmarshal([]byte(sentContent), &card); err != nil {
		t.Fatal(err)
	}
	approveVal := card.Elements[1].Actions[0].Value

	// 1. Test encrypted URL verification challenge
	challengePlain, _ := json.Marshal(map[string]any{
		"type":      "url_verification",
		"token":     vtok,
		"challenge": "chal-xyz",
	})
	challengeRaw, _ := json.Marshal(map[string]string{"encrypt": encryptForTest(t, ekey, challengePlain)})
	ts, nonce := "1700000000", "nonce1"
	sum := sha256.Sum256([]byte(ts + nonce + ekey + string(challengeRaw)))
	hdr := http.Header{}
	hdr.Set("X-Lark-Request-Timestamp", ts)
	hdr.Set("X-Lark-Request-Nonce", nonce)
	hdr.Set("X-Lark-Signature", hex.EncodeToString(sum[:]))
	res := n.HandleWebhook(hdr, challengeRaw, "https://vault.example.com/#approvals", nil)
	if res.Status != 200 {
		t.Fatalf("expected 200 for challenge, got %d: %+v", res.Status, res.Body)
	}

	// 2. Test v2 card action trigger callback
	var decidedID string
	var decidedAccept bool
	eventPlain, _ := json.Marshal(map[string]any{
		"schema": "2.0",
		"header": map[string]string{"event_type": "card.action.trigger", "token": vtok},
		"event":  map[string]any{"action": map[string]any{"value": approveVal}},
	})
	eventRaw, _ := json.Marshal(map[string]string{"encrypt": encryptForTest(t, ekey, eventPlain)})
	sum2 := sha256.Sum256([]byte(ts + nonce + ekey + string(eventRaw)))
	hdr.Set("X-Lark-Signature", hex.EncodeToString(sum2[:]))
	res = n.HandleWebhook(hdr, eventRaw, "https://vault.example.com/#approvals", func(requestID string, accept bool) error {
		decidedID, decidedAccept = requestID, accept
		return nil
	})
	if res.Status != 200 {
		t.Fatalf("expected 200 for v2 callback, got %d: %+v", res.Status, res.Body)
	}
	if decidedID != "req-1" || !decidedAccept {
		t.Fatalf("unexpected decision: id=%q accept=%v", decidedID, decidedAccept)
	}

	// 3. Forged signature must be rejected
	approveVal["sig"] = "forged"
	forgedPlain, _ := json.Marshal(map[string]any{
		"schema": "2.0",
		"header": map[string]string{"event_type": "card.action.trigger", "token": vtok},
		"event":  map[string]any{"action": map[string]any{"value": approveVal}},
	})
	forgedRaw, _ := json.Marshal(map[string]string{"encrypt": encryptForTest(t, ekey, forgedPlain)})
	sum3 := sha256.Sum256([]byte(ts + nonce + ekey + string(forgedRaw)))
	hdr.Set("X-Lark-Signature", hex.EncodeToString(sum3[:]))
	res = n.HandleWebhook(hdr, forgedRaw, "https://vault.example.com/#approvals", func(string, bool) error {
		t.Fatal("forged action should not reach decide")
		return nil
	})
	if res.Status != http.StatusForbidden {
		t.Fatalf("expected 403 for forged sig, got %d", res.Status)
	}
}
