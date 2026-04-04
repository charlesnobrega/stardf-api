package main

import (
	"log"
	"net/http"
	"os"

	"github.com/charlesnobrega/stardf-api/internal/handler"
	"github.com/charlesnobrega/stardf-api/internal/store"
)

func main() {
	db, err := store.New(os.Getenv("DATABASE_URL"))
	if err != nil {
		log.Fatalf("failed to open database: %v", err)
	}
	defer db.Close()

	if err := db.Migrate(); err != nil {
		log.Fatalf("failed to migrate database: %v", err)
	}

	h := handler.New(db)

	mux := http.NewServeMux()
	mux.HandleFunc("/health", h.Health)
	mux.HandleFunc("/vip/validate", h.VIPValidate)
	mux.HandleFunc("/webhook/livepix", h.LivePixWebhook)
	mux.HandleFunc("/suggestions", h.SourceSuggestion)
	mux.HandleFunc("/mobile/search", h.MobileSearch)
	mux.HandleFunc("/mobile/episodes", h.MobileEpisodes)
	mux.HandleFunc("/mobile/stream", h.MobileStream)

	port := os.Getenv("PORT")
	if port == "" {
		port = "3000"
	}

	log.Printf("stardf-api listening on :%s", port)
	if err := http.ListenAndServe(":"+port, mux); err != nil {
		log.Fatalf("server error: %v", err)
	}
}
