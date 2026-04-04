package handler

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/charlesnobrega/stardf-api/internal/livepix"
	"github.com/charlesnobrega/stardf-api/internal/store"
)

type Handler struct {
	db      *store.DB
	livepix *livepix.Client
}

func New(db *store.DB) *Handler {
	return &Handler{
		db:      db,
		livepix: livepix.New(os.Getenv("LIVEPIX_CLIENT_ID"), os.Getenv("LIVEPIX_CLIENT_SECRET")),
	}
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
