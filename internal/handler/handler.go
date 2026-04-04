package handler

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/charlesnobrega/stardf-api/internal/livepix"
	"github.com/charlesnobrega/stardf-api/internal/store"
)

type Handler struct {
	db            *store.DB
	livepix       *livepix.Client
	webhookSecret string
	// simple in-memory rate limiter: IP -> last request time + count
	rateMu  sync.Mutex
	rateMap map[string]*rateEntry
}

type rateEntry struct {
	count    int
	windowAt time.Time
}

const (
	rateWindow   = time.Minute
	rateMaxCalls = 30 // max 30 calls per minute per IP
)

func New(db *store.DB) *Handler {
	h := &Handler{
		db:            db,
		livepix:       livepix.New(os.Getenv("LIVEPIX_CLIENT_ID"), os.Getenv("LIVEPIX_CLIENT_SECRET")),
		webhookSecret: os.Getenv("STARDF_WEBHOOK_SECRET"),
		rateMap:       make(map[string]*rateEntry),
	}
	// Clean up rate map every 5 minutes
	go func() {
		for range time.Tick(5 * time.Minute) {
			h.rateMu.Lock()
			now := time.Now()
			for ip, e := range h.rateMap {
				if now.Sub(e.windowAt) > rateWindow {
					delete(h.rateMap, ip)
				}
			}
			h.rateMu.Unlock()
		}
	}()
	return h
}

func (h *Handler) checkRateLimit(r *http.Request) bool {
	ip := r.RemoteAddr
	if forwarded := r.Header.Get("X-Forwarded-For"); forwarded != "" {
		ip = strings.Split(forwarded, ",")[0]
	}
	ip = strings.TrimSpace(ip)

	h.rateMu.Lock()
	defer h.rateMu.Unlock()

	now := time.Now()
	e, ok := h.rateMap[ip]
	if !ok || now.Sub(e.windowAt) > rateWindow {
		h.rateMap[ip] = &rateEntry{count: 1, windowAt: now}
		return true
	}
	e.count++
	return e.count <= rateMaxCalls
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

// Health — GET /health
func (h *Handler) Health(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// VIPValidate — POST /vip/validate
// Body: { "anilist_id": 12345 }
// Returns: { "active": true/false, "expires_at": "..." }
func (h *Handler) VIPValidate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !h.checkRateLimit(r) {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "rate limit exceeded"})
		return
	}

	var req struct {
		AniListID int `json:"anilist_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.AniListID == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "anilist_id required"})
		return
	}

	sub, err := h.db.Get(req.AniListID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "db error"})
		return
	}

	if sub == nil || !sub.Active {
		writeJSON(w, http.StatusOK, map[string]any{
			"active": false,
		})
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"active":     true,
		"plan":       sub.Plan,
		"expires_at": sub.ExpiresAt.Format(time.RFC3339),
	})
}

// LivePixWebhook — POST /webhook/livepix
// Receives subscription events from LivePix
func (h *Handler) LivePixWebhook(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	// Validate webhook secret if configured
	if h.webhookSecret != "" {
		secret := strings.TrimSpace(r.Header.Get("X-Webhook-Secret"))
		if secret == "" {
			secret = strings.TrimSpace(r.URL.Query().Get("secret"))
		}
		if secret != h.webhookSecret {
			log.Printf("livepix webhook: invalid secret from %s", r.RemoteAddr)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
	}

	var payload struct {
		UserID   string `json:"userId"`
		ClientID string `json:"clientId"`
		Event    string `json:"event"` // "new" | "cancelled"
		Resource struct {
			ID   string `json:"id"`
			Type string `json:"type"` // "subscription" | "payment"
		} `json:"resource"`
	}

	if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid payload"})
		return
	}

	log.Printf("livepix webhook: event=%s type=%s id=%s", payload.Event, payload.Resource.Type, payload.Resource.ID)

	// Only handle subscription events
	if payload.Resource.Type != "subscription" {
		w.WriteHeader(http.StatusOK)
		return
	}

	// Fetch full subscription details from LivePix
	sub, err := h.livepix.GetSubscription(payload.Resource.ID)
	if err != nil {
		log.Printf("livepix: failed to fetch subscription %s: %v", payload.Resource.ID, err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to fetch subscription"})
		return
	}

	// subscriber username format: "anilist:{id}" — e.g. "anilist:7742615"
	anilistID, err := extractAniListID(sub.Subscriber)
	if err != nil {
		log.Printf("livepix: cannot extract anilist_id from subscriber %q: %v", sub.Subscriber, err)
		// Still return 200 so LivePix doesn't retry
		w.WriteHeader(http.StatusOK)
		return
	}

	active := payload.Event == "new" && sub.Status == "active"
	expiresAt := time.Now().AddDate(0, 1, 0) // default 30 days
	if sub.RenewAt != "" {
		if t, err := time.Parse(time.RFC3339, sub.RenewAt); err == nil {
			expiresAt = t
		}
	}
	if !active {
		expiresAt = time.Now()
	}

	if err := h.db.Upsert(store.Subscription{
		AniListID: anilistID,
		Plan:      fmt.Sprintf("vip_%s", sub.Recurrence),
		Active:    active,
		ExpiresAt: expiresAt,
		LivePixID: sub.ID,
	}); err != nil {
		log.Printf("livepix: failed to upsert subscription for anilist_id %d: %v", anilistID, err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "db error"})
		return
	}

	log.Printf("livepix: anilist_id=%d active=%v expires=%s", anilistID, active, expiresAt.Format(time.RFC3339))
	w.WriteHeader(http.StatusOK)
}

// extractAniListID parses "anilist:12345" → 12345
func extractAniListID(subscriber string) (int, error) {
	parts := strings.SplitN(subscriber, ":", 2)
	if len(parts) != 2 || parts[0] != "anilist" {
		return 0, fmt.Errorf("expected format anilist:{id}, got %q", subscriber)
	}
	id, err := strconv.Atoi(strings.TrimSpace(parts[1]))
	if err != nil || id == 0 {
		return 0, fmt.Errorf("invalid anilist id %q", parts[1])
	}
	return id, nil
}
