package handlers

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgconn"

	"jarvis/backend/internal/ai"
	"jarvis/backend/internal/connectors"
	"jarvis/backend/internal/storage"
)

type Handler struct {
	DB                *sql.DB
	Store             *storage.Local
	AI                *ai.Client
	Fetcher           *connectors.Fetcher
	MaxUploadSize     int64
	GmailClientID     string
	GmailClientSecret string
	GmailRefreshToken string
	GmailUser         string
}

func (h Handler) Health(c *gin.Context) {
	dbStatus := "not_configured"
	if h.DB != nil {
		ctx, cancel := context.WithTimeout(c.Request.Context(), 3*time.Second)
		defer cancel()
		if err := h.DB.PingContext(ctx); err == nil {
			dbStatus = "connected"
		} else {
			dbStatus = "unavailable"
		}
	}
	aiStatus := "not_configured"
	model := ""
	if h.AI.Enabled() {
		aiStatus, model = "configured", h.AI.Model
	}
	c.JSON(http.StatusOK, gin.H{
		"status":          "ok",
		"database":        dbStatus,
		"ai":              aiStatus,
		"ai_model":        model,
		"storage":         h.Store != nil,
		"max_upload_mb":   h.MaxUploadSize >> 20,
		"time":            time.Now().UTC().Format(time.RFC3339),
		"job_connectors":  connectors.Providers,
		"job_feeds":       h.feedIDs(),
		"resume_formats":  []string{".pdf", ".docx", ".txt", ".md"},
		"analysis_engine": "built-in (offline)",
	})
}

// Stats powers the overview dashboard.
func (h Handler) Stats(c *gin.Context) {
	if !h.requireDB(c) {
		return
	}
	ctx := c.Request.Context()
	out := gin.H{}
	counts := []struct {
		key, query string
	}{
		{"companies", `SELECT COUNT(*) FROM companies`},
		{"jobs", `SELECT COUNT(*) FROM jobs`},
		{"jobs_new_7d", `SELECT COUNT(*) FROM jobs WHERE first_seen_at > NOW() - INTERVAL '7 days'`},
		{"jobs_interested", `SELECT COUNT(*) FROM jobs WHERE status = 'interested'`},
		{"applications", `SELECT COUNT(*) FROM applications`},
		{"resumes", `SELECT COUNT(*) FROM resumes`},
		{"best_resume_score", `SELECT COALESCE(MAX(score), 0) FROM resumes`},
	}
	for _, q := range counts {
		var n int64
		if err := h.DB.QueryRowContext(ctx, q.query).Scan(&n); err != nil {
			serverError(c, err)
			return
		}
		out[q.key] = n
	}

	byStatus := map[string]int64{}
	rows, err := h.DB.QueryContext(ctx, `SELECT status, COUNT(*) FROM applications GROUP BY status`)
	if err != nil {
		serverError(c, err)
		return
	}
	for rows.Next() {
		var s string
		var n int64
		if err := rows.Scan(&s, &n); err == nil {
			byStatus[s] = n
		}
	}
	rows.Close()
	out["applications_by_status"] = byStatus

	type day struct {
		Date  string `json:"date"`
		Count int64  `json:"count"`
	}
	series := []day{}
	rows, err = h.DB.QueryContext(ctx, `
		SELECT to_char(d::date, 'YYYY-MM-DD'), COUNT(j.id)
		FROM generate_series(CURRENT_DATE - INTERVAL '13 days', CURRENT_DATE, INTERVAL '1 day') d
		LEFT JOIN jobs j ON j.first_seen_at::date = d::date
		GROUP BY d ORDER BY d`)
	if err != nil {
		serverError(c, err)
		return
	}
	for rows.Next() {
		var d day
		if err := rows.Scan(&d.Date, &d.Count); err == nil {
			series = append(series, d)
		}
	}
	rows.Close()
	out["jobs_per_day"] = series

	var lastScan sql.NullTime
	_ = h.DB.QueryRowContext(ctx, `SELECT MAX(created_at) FROM scan_runs`).Scan(&lastScan)
	out["last_scan_at"] = nullTime(lastScan)

	c.JSON(http.StatusOK, gin.H{"data": out})
}

func (h Handler) requireDB(c *gin.Context) bool {
	if h.DB == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{
			"error": "database is not configured or unavailable; set DATABASE_URL and run migrations",
			"code":  "db_unavailable",
		})
		return false
	}
	return true
}

func parseID(c *gin.Context) (int64, bool) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		badRequest(c, "invalid id")
		return 0, false
	}
	return id, true
}

func badRequest(c *gin.Context, msg string) {
	c.JSON(http.StatusBadRequest, gin.H{"error": msg})
}

func notFound(c *gin.Context, what string) {
	c.JSON(http.StatusNotFound, gin.H{"error": what + " not found"})
}

func serverError(c *gin.Context, err error) {
	log.Printf("%s %s: %v", c.Request.Method, c.FullPath(), err)
	c.JSON(http.StatusInternalServerError, gin.H{"error": "database operation failed"})
}

func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

func isFKViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23503"
}

func nullTime(t sql.NullTime) *string {
	if !t.Valid {
		return nil
	}
	v := t.Time.UTC().Format(time.RFC3339)
	return &v
}

func fmtTime(t time.Time) string { return t.UTC().Format(time.RFC3339) }

func clampInt(v string, def, min, max int) int {
	n, err := strconv.Atoi(v)
	if err != nil {
		return def
	}
	if n < min {
		return min
	}
	if n > max {
		return max
	}
	return n
}

func (h Handler) feedIDs() []string {
	ids := []string{}
	if h.Fetcher == nil {
		return ids
	}
	for _, f := range h.Fetcher.Feeds() {
		if f.Enabled {
			ids = append(ids, f.ID)
		}
	}
	return ids
}
