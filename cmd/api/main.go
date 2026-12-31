package main

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
	_ "time/tzdata"

	"github.com/gin-gonic/gin"

	"jarvis/backend/internal/ai"
	"jarvis/backend/internal/config"
	"jarvis/backend/internal/connectors"
	"jarvis/backend/internal/database"
	"jarvis/backend/internal/handlers"
	"jarvis/backend/internal/server"
	"jarvis/backend/internal/storage"
)

func main() {
	cfg := config.Load()
	if cfg.AppEnv == "production" {
		gin.SetMode(gin.ReleaseMode)
	}

	var db *sql.DB
	if cfg.DatabaseURL != "" {
		connected, err := database.Connect(cfg.DatabaseURL)
		if err != nil {
			log.Printf("database unavailable: %v", err)
		} else {
			db = connected
			defer db.Close()
		}
	} else {
		log.Println("DATABASE_URL is empty; starting API without database")
	}

	store, err := storage.NewLocal(cfg.UploadDir)
	if err != nil {
		log.Fatalf("storage: %v", err)
	}
	aiClient := ai.New(cfg.AIBaseURL, cfg.AIAPIKey, cfg.AIModel)
	if aiClient.Enabled() {
		log.Printf("AI review enabled (model %s)", cfg.AIModel)
	} else {
		log.Println("AI review disabled (set AI_BASE_URL / AI_MODEL to enable)")
	}

	fetcher := connectors.NewFetcher(connectors.Keys{
		Country: cfg.JobCountry, AdzunaAppID: cfg.AdzunaAppID, AdzunaAppKey: cfg.AdzunaAppKey,
		JoobleKey: cfg.JoobleAPIKey, JSearchAPIKey: cfg.JSearchAPIKey, FindworkKey: cfg.FindworkKey,
	})
	var enabled []string
	for _, f := range fetcher.Feeds() {
		if f.Enabled {
			enabled = append(enabled, f.ID)
		}
	}
	log.Printf("job feeds enabled: %s", strings.Join(enabled, ", "))

	h := handlers.Handler{DB: db, Store: store, AI: aiClient, Fetcher: fetcher, MaxUploadSize: cfg.MaxUploadSize,
		GmailClientID: cfg.GmailClientID, GmailClientSecret: cfg.GmailClientSecret,
		GmailRefreshToken: cfg.GmailRefreshToken, GmailUser: cfg.GmailUser}
	srv := &http.Server{
		Addr:              ":" + cfg.Port,
		Handler:           server.New(h, cfg.FrontendOrigins),
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		log.Printf("JARVIS API listening on :%s", cfg.Port)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatal(err)
		}
	}()

	bgCtx, stopBg := context.WithCancel(context.Background())
	defer stopBg()
	if cfg.AutoScanHours > 0 {
		go h.AutoScan(bgCtx, time.Duration(cfg.AutoScanHours)*time.Hour)
	}
	if db != nil && cfg.JSearchAPIKey != "" {
		location, err := time.LoadLocation("Asia/Kolkata")
		if err != nil {
			log.Printf("JSearch daily scheduler disabled: %v", err)
		} else {
			go h.AutoDailyJobFeedScan(bgCtx, location)
		}
	}

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	<-stop
	log.Println("shutting down…")
	stopBg()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = srv.Shutdown(ctx)
}
