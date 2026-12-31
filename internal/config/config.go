package config

import (
	"os"
	"strconv"
	"strings"

	"github.com/joho/godotenv"
)

type Config struct {
	AppEnv          string
	Port            string
	FrontendOrigins []string
	DatabaseURL     string

	// Resume file storage (local disk).
	UploadDir     string
	MaxUploadSize int64 // bytes

	// Optional AI review. Any OpenAI-compatible chat completions API works:
	// Groq, Google Gemini (OpenAI-compatible endpoint), OpenRouter, or a local Ollama.
	AIBaseURL string
	AIAPIKey  string
	AIModel   string

	GmailClientID     string
	GmailClientSecret string
	GmailRefreshToken string
	GmailUser         string

	// Optional keys for keyword job feeds (all have free tiers). Key-free feeds always work.
	JobCountry    string // two-letter country for Adzuna / JSearch, default "in"
	AdzunaAppID   string
	AdzunaAppKey  string
	JoobleAPIKey  string
	JSearchAPIKey string // OpenWeb Ninja JSearch API key
	RapidAPIKey   string // legacy RapidAPI key
	FindworkKey   string
	AutoScanHours int // >0: re-scan companies + saved searches every N hours
}

func Load() Config {
	_ = godotenv.Load()
	maxMB, err := strconv.Atoi(get("MAX_UPLOAD_MB", "5"))
	if err != nil || maxMB <= 0 {
		maxMB = 5
	}
	autoHours, err := strconv.Atoi(get("AUTO_SCAN_HOURS", "0"))
	if err != nil || autoHours < 0 {
		autoHours = 0
	}
	return Config{
		AppEnv:            get("APP_ENV", "development"),
		Port:              get("PORT", "8080"),
		FrontendOrigins:   splitList(get("FRONTEND_ORIGIN", "http://localhost:3000")),
		DatabaseURL:       os.Getenv("DATABASE_URL"),
		UploadDir:         get("UPLOAD_DIR", "uploads"),
		MaxUploadSize:     int64(maxMB) << 20,
		AIBaseURL:         strings.TrimRight(os.Getenv("AI_BASE_URL"), "/"),
		AIAPIKey:          os.Getenv("AI_API_KEY"),
		AIModel:           os.Getenv("AI_MODEL"),
		GmailClientID:     os.Getenv("GMAIL_CLIENT_ID"),
		GmailClientSecret: os.Getenv("GMAIL_CLIENT_SECRET"),
		GmailRefreshToken: os.Getenv("GMAIL_REFRESH_TOKEN"),
		GmailUser:         get("GMAIL_USER", "omwakchaure1818@gmail.com"),
		JobCountry:        get("JOB_SEARCH_COUNTRY", "in"),
		AdzunaAppID:       os.Getenv("ADZUNA_APP_ID"),
		AdzunaAppKey:      os.Getenv("ADZUNA_APP_KEY"),
		JoobleAPIKey:      os.Getenv("JOOBLE_API_KEY"),
		JSearchAPIKey:     os.Getenv("JSEARCH_API_KEY"),
		RapidAPIKey:       os.Getenv("RAPIDAPI_KEY"),
		FindworkKey:       os.Getenv("FINDWORK_API_KEY"),
		AutoScanHours:     autoHours,
	}
}

func get(key, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return fallback
}

func splitList(value string) []string {
	var out []string
	for _, part := range strings.Split(value, ",") {
		if part = strings.TrimRight(strings.TrimSpace(part), "/"); part != "" {
			out = append(out, part)
		}
	}
	return out
}
