package handler

import (
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	gh "github.com/charlesnobrega/stardf-api/internal/github"
	"github.com/charlesnobrega/stardf-api/internal/livepix"
	"github.com/charlesnobrega/stardf-api/internal/store"
)

func splitHostPort(addr string) (string, string, error) {
	return net.SplitHostPort(addr)
}

type Handler struct {
	db            *store.DB
	livepix       *livepix.Client
	github        *gh.IssueClient
	webhookSecret string
	rateMu        sync.Mutex
	rateMap       map[string]*rateEntry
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
		github:        gh.NewIssueClient(),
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
	// Railway sets X-Real-IP with the actual client IP.
	// Never trust X-Forwarded-For from the client — it can be spoofed.
	ip := strings.TrimSpace(r.Header.Get("X-Real-IP"))
	if ip == "" {
		// Fallback for local dev
		ip = r.RemoteAddr
		if host, _, err := splitHostPort(ip); err == nil {
			ip = host
		}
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

	// Validate webhook secret — fail-closed: if secret not configured, reject all.
	if h.webhookSecret == "" {
		log.Printf("livepix webhook: STARDF_WEBHOOK_SECRET not configured, rejecting request")
		http.Error(w, "webhook not configured", http.StatusServiceUnavailable)
		return
	}
	// Only accept secret from header — never from query string (avoids log leakage).
	secret := strings.TrimSpace(r.Header.Get("X-Webhook-Secret"))
	if subtle.ConstantTimeCompare([]byte(secret), []byte(h.webhookSecret)) != 1 {
		log.Printf("livepix webhook: invalid secret from %s", r.RemoteAddr)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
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

// SourceSuggestion — POST /suggestions
// Body: { "anilist_id": 113415, "anime_name": "Jujutsu Kaisen", "url": "https://...", "source_name": "AnimeFire" }
func (h *Handler) SourceSuggestion(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !h.checkRateLimit(r) {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "rate limit exceeded"})
		return
	}

	var req struct {
		AniListID  int    `json:"anilist_id"`
		AnimeName  string `json:"anime_name"`
		URL        string `json:"url"`
		SourceName string `json:"source_name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid payload"})
		return
	}

	// Validate URL
	req.URL = strings.TrimSpace(req.URL)
	if req.URL == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "url is required"})
		return
	}
	parsed, err := url.Parse(req.URL)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid url"})
		return
	}

	animeName := strings.TrimSpace(req.AnimeName)
	if animeName == "" {
		animeName = fmt.Sprintf("AniList #%d", req.AniListID)
	}
	sourceName := strings.TrimSpace(req.SourceName)
	if sourceName == "" {
		sourceName = parsed.Host
	}

	// Create GitHub issue
	title := fmt.Sprintf("[Suggestion] %s — %s", animeName, sourceName)
	body := fmt.Sprintf("## Sugestão de Fonte\n\n"+
		"**Anime:** %s\n"+
		"**AniList ID:** %d\n"+
		"**Fonte:** %s\n"+
		"**URL:** %s\n\n"+
		"---\n"+
		"*Enviado automaticamente pelo StarDF-Anime*",
		animeName, req.AniListID, sourceName, req.URL)

	issueURL, err := h.github.CreateIssue(title, body, []string{"source-suggestion"})
	if err != nil {
		log.Printf("suggestion: failed to create github issue: %v", err)
		// Still return success to user — log internally
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":      true,
			"message": "Sugestão recebida. Obrigado pela contribuição!",
		})
		return
	}

	log.Printf("suggestion: issue created for %q (%d): %s", animeName, req.AniListID, issueURL)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"message":  "Sugestão enviada com sucesso!",
		"issueUrl": issueURL,
	})
}

// MobileSearch — GET /mobile/search?q=...&type=anime
// Proxies search to the StarDF-Anime web API configured via STARDF_WEB_URL
func (h *Handler) MobileSearch(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !h.checkRateLimit(r) {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "rate limit exceeded"})
		return
	}

	query := strings.TrimSpace(r.URL.Query().Get("q"))
	mediaType := strings.TrimSpace(r.URL.Query().Get("type"))
	if query == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "q is required"})
		return
	}
	if mediaType == "" {
		mediaType = "anime"
	}

	webURL := strings.TrimSpace(os.Getenv("STARDF_WEB_URL"))
	if webURL == "" {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "STARDF_WEB_URL not configured"})
		return
	}

	proxyURL := fmt.Sprintf("%s/api/search?q=%s&type=%s",
		strings.TrimRight(webURL, "/"),
		url.QueryEscape(query),
		url.QueryEscape(mediaType),
	)

	client := &http.Client{Timeout: 20 * time.Second}
	resp, err := client.Get(proxyURL)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "upstream unavailable"})
		return
	}
	defer resp.Body.Close()

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}

// MobileEpisodes — GET /mobile/episodes?url=...&source=...
func (h *Handler) MobileEpisodes(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !h.checkRateLimit(r) {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "rate limit exceeded"})
		return
	}

	epURL := strings.TrimSpace(r.URL.Query().Get("url"))
	source := strings.TrimSpace(r.URL.Query().Get("source"))
	if epURL == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "url is required"})
		return
	}

	webURL := strings.TrimSpace(os.Getenv("STARDF_WEB_URL"))
	if webURL == "" {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "STARDF_WEB_URL not configured"})
		return
	}

	proxyURL := fmt.Sprintf("%s/api/episodes?url=%s&source=%s",
		strings.TrimRight(webURL, "/"),
		url.QueryEscape(epURL),
		url.QueryEscape(source),
	)

	client := &http.Client{Timeout: 20 * time.Second}
	resp, err := client.Get(proxyURL)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "upstream unavailable"})
		return
	}
	defer resp.Body.Close()

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}

// MobileStream — GET /mobile/stream?url=...&source=...
func (h *Handler) MobileStream(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !h.checkRateLimit(r) {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "rate limit exceeded"})
		return
	}

	streamURL := strings.TrimSpace(r.URL.Query().Get("url"))
	source := strings.TrimSpace(r.URL.Query().Get("source"))
	if streamURL == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "url is required"})
		return
	}

	webURL := strings.TrimSpace(os.Getenv("STARDF_WEB_URL"))
	if webURL == "" {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "STARDF_WEB_URL not configured"})
		return
	}

	proxyURL := fmt.Sprintf("%s/api/stream?url=%s&source=%s",
		strings.TrimRight(webURL, "/"),
		url.QueryEscape(streamURL),
		url.QueryEscape(source),
	)

	client := &http.Client{Timeout: 20 * time.Second}
	resp, err := client.Get(proxyURL)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "upstream unavailable"})
		return
	}
	defer resp.Body.Close()

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}
