package server

import (
	"encoding/json"
	"testing"
)

func TestStateRenewsLostSessionWithoutInheritingWebAuthentication(t *testing.T) {
	b := setupHTTP(t)
	b.app.mu.Lock()
	b.app.sessions = map[string]*webSession{}
	b.app.mu.Unlock()
	code, raw := b.request("GET", "/api/state", nil, "")
	if code != 200 {
		t.Fatalf("session renewal: %d %s", code, raw)
	}
	var state struct {
		CSRF          string
		Authenticated bool
	}
	if err := json.Unmarshal(raw, &state); err != nil {
		t.Fatal(err)
	}
	if state.CSRF == "" || state.CSRF == b.csrf || state.Authenticated {
		t.Fatal("unsafe session renewal", state)
	}
	b.csrf = state.CSRF
	code, _ = b.request("GET", "/api/entries", nil, "")
	if code != 401 {
		t.Fatal("new session inherited authorization", code)
	}
}
