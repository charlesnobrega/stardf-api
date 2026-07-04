package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/charlesnobrega/stardf-api/internal/store"
)

func newTestHandler(t *testing.T) *Handler {
	t.Helper()
	db, err := store.New(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("store.New: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Migrate(); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	return New(db)
}

func postJSON(t *testing.T, h http.HandlerFunc, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h(w, req)
	return w
}

func TestVIPValidateRejectsGet(t *testing.T) {
	h := newTestHandler(t)
	req := httptest.NewRequest(http.MethodGet, "/vip/validate", nil)
	w := httptest.NewRecorder()
	h.VIPValidate(w, req)
	if w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405, got %d", w.Code)
	}
}

func TestVIPValidateRejectsBadInput(t *testing.T) {
	h := newTestHandler(t)
	for _, body := range []string{``, `{}`, `{"anilist_id": 0}`, `{"anilist_id": -5}`, `not json`} {
		w := postJSON(t, h.VIPValidate, "/vip/validate", body)
		if w.Code != http.StatusBadRequest {
			t.Errorf("body %q: expected 400, got %d", body, w.Code)
		}
	}
}

func TestVIPValidateUnknownUserInactive(t *testing.T) {
	h := newTestHandler(t)
	w := postJSON(t, h.VIPValidate, "/vip/validate", `{"anilist_id": 12345}`)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
	var resp struct {
		Active bool `json:"active"`
	}
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.Active {
		t.Fatal("unknown user must not be active")
	}
}

func TestVIPValidateActiveUser(t *testing.T) {
	h := newTestHandler(t)
	err := h.db.Upsert(store.Subscription{
		AniListID: 777,
		Plan:      "vip_monthly",
		Active:    true,
		ExpiresAt: time.Now().Add(24 * time.Hour),
	})
	if err != nil {
		t.Fatalf("Upsert: %v", err)
	}

	w := postJSON(t, h.VIPValidate, "/vip/validate", `{"anilist_id": 777}`)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
	var resp struct {
		Active bool   `json:"active"`
		Plan   string `json:"plan"`
	}
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !resp.Active || resp.Plan != "vip_monthly" {
		t.Fatalf("unexpected response: %+v", resp)
	}
}

func TestWebhookFailClosedWithoutSecret(t *testing.T) {
	h := newTestHandler(t)
	h.webhookSecret = "" // simulate missing STARDF_WEBHOOK_SECRET
	w := postJSON(t, h.LivePixWebhook, "/webhook/livepix", `{"event":"new"}`)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 fail-closed, got %d", w.Code)
	}
}

func TestWebhookRejectsWrongSecret(t *testing.T) {
	h := newTestHandler(t)
	h.webhookSecret = "correct-secret"
	req := httptest.NewRequest(http.MethodPost, "/webhook/livepix", strings.NewReader(`{"event":"new"}`))
	req.Header.Set("X-Webhook-Secret", "wrong-secret")
	w := httptest.NewRecorder()
	h.LivePixWebhook(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", w.Code)
	}
}

func TestExtractAniListID(t *testing.T) {
	cases := []struct {
		in      string
		want    int
		wantErr bool
	}{
		{"anilist:7742615", 7742615, false},
		{"anilist: 42", 42, false},
		{"anilist:0", 0, true},
		{"anilist:abc", 0, true},
		{"discord:123", 0, true},
		{"7742615", 0, true},
		{"", 0, true},
	}
	for _, c := range cases {
		got, err := extractAniListID(c.in)
		if c.wantErr {
			if err == nil {
				t.Errorf("%q: expected error, got id=%d", c.in, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("%q: unexpected error: %v", c.in, err)
			continue
		}
		if got != c.want {
			t.Errorf("%q: got %d want %d", c.in, got, c.want)
		}
	}
}

func TestRateLimitBlocksAfterMax(t *testing.T) {
	h := newTestHandler(t)
	mkReq := func() *http.Request {
		r := httptest.NewRequest(http.MethodPost, "/vip/validate", nil)
		r.Header.Set("X-Real-IP", "203.0.113.7")
		return r
	}
	for i := 0; i < rateMaxCalls; i++ {
		if !h.checkRateLimit(mkReq()) {
			t.Fatalf("call %d should be allowed", i+1)
		}
	}
	if h.checkRateLimit(mkReq()) {
		t.Fatalf("call %d should be blocked", rateMaxCalls+1)
	}

	// A different IP is unaffected.
	other := httptest.NewRequest(http.MethodPost, "/vip/validate", nil)
	other.Header.Set("X-Real-IP", "198.51.100.9")
	if !h.checkRateLimit(other) {
		t.Fatal("different IP must have its own window")
	}
}
