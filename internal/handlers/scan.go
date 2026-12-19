package handlers

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"jarvis/backend/internal/connectors"
)

type ScanResult struct {
	CompanyID   int64  `json:"company_id"`
	CompanyName string `json:"company_name"`
	Provider    string `json:"provider"`
	JobsFound   int    `json:"jobs_found"`
	NewJobs     int    `json:"new_jobs"`
	Error       string `json:"error,omitempty"`
}

type companyRef struct {
	ID         int64
	Name       string
	CareersURL string
}

// scanCompany fetches a company's job board and upserts its jobs.
func (h Handler) scanCompany(ctx context.Context, co companyRef) ScanResult {
	res := ScanResult{CompanyID: co.ID, CompanyName: co.Name}
	src, err := connectors.Detect(co.CareersURL)
	if err != nil {
		res.Error = err.Error()
		return res
	}
	res.Provider = src.Provider
	fetchCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	jobs, err := h.Fetcher.Fetch(fetchCtx, src)
	if err != nil {
		res.Error = err.Error()
		return res
	}
	res.JobsFound = len(jobs)

	tx, err := h.DB.BeginTx(ctx, nil)
	if err != nil {
		res.Error = "database error"
		return res
	}
	defer tx.Rollback()
	stmt, err := tx.PrepareContext(ctx, `
		INSERT INTO jobs (company_id, external_id, title, company_name, location, employment_type,
		                  description, source_name, source_url, posted_at, is_remote, contact_email, contact_phone)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $5 ILIKE '%remote%', $11, $12)
		ON CONFLICT (source_name, external_id) DO UPDATE SET
			company_id = EXCLUDED.company_id, title = EXCLUDED.title, company_name = EXCLUDED.company_name,
			location = EXCLUDED.location, employment_type = EXCLUDED.employment_type, is_remote = EXCLUDED.is_remote,
			description = CASE WHEN EXCLUDED.description <> '' THEN EXCLUDED.description ELSE jobs.description END,
			source_url = EXCLUDED.source_url, posted_at = COALESCE(EXCLUDED.posted_at, jobs.posted_at),
			contact_email = CASE WHEN EXCLUDED.contact_email <> '' THEN EXCLUDED.contact_email ELSE jobs.contact_email END,
			contact_phone = CASE WHEN EXCLUDED.contact_phone <> '' THEN EXCLUDED.contact_phone ELSE jobs.contact_phone END
		RETURNING (xmax = 0)`)
	if err != nil {
		res.Error = "database error"
		return res
	}
	defer stmt.Close()
	// The provider and external posting ID are the stable de-duplication key.
	sourceName := src.Provider
	for _, j := range jobs {
		if j.ExternalID == "" || j.Title == "" {
			continue
		}
		var inserted bool
		email, phone := extractJobContacts(j.Description)
		if err := stmt.QueryRowContext(ctx, co.ID, j.ExternalID, j.Title, co.Name, j.Location, j.EmploymentType,
			j.Description, sourceName, j.URL, j.PostedAt, email, phone).Scan(&inserted); err != nil {
			res.Error = "database error while saving jobs"
			return res
		}
		if inserted {
			res.NewJobs++
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE companies SET last_scanned_at = NOW() WHERE id = $1`, co.ID); err != nil {
		res.Error = "database error"
		return res
	}
	if err := tx.Commit(); err != nil {
		res.Error = "database error"
	}
	return res
}

func (h Handler) recordRun(ctx context.Context, companyID *int64, started time.Time, results []ScanResult) int64 {
	found, errs := 0, []string{}
	var details []string
	for _, r := range results {
		found += r.NewJobs
		if r.Error != "" {
			errs = append(errs, r.CompanyName+": "+r.Error)
			details = append(details, fmt.Sprintf("%s — error", r.CompanyName))
		} else {
			details = append(details, fmt.Sprintf("%s — %d jobs (%d new)", r.CompanyName, r.JobsFound, r.NewJobs))
		}
	}
	status := "succeeded"
	if len(errs) == len(results) && len(results) > 0 {
		status = "failed"
	} else if len(errs) > 0 {
		status = "partial"
	}
	var id int64
	_ = h.DB.QueryRowContext(ctx, `
		INSERT INTO scan_runs (status, started_at, finished_at, companies_scanned, jobs_found, error_message, company_id, details)
		VALUES ($1, $2, NOW(), $3, $4, $5, $6, $7) RETURNING id`,
		status, started, len(results), found, strings.Join(errs, "\n"), companyID, strings.Join(details, "\n")).Scan(&id)
	return id
}

// ScanCompany scans one company's job board.
func (h Handler) ScanCompany(c *gin.Context) {
	if !h.requireDB(c) {
		return
	}
	id, ok := parseID(c)
	if !ok {
		return
	}
	var co companyRef
	err := h.DB.QueryRowContext(c.Request.Context(), `SELECT id, name, careers_url FROM companies WHERE id = $1`, id).
		Scan(&co.ID, &co.Name, &co.CareersURL)
	if errors.Is(err, sql.ErrNoRows) {
		notFound(c, "company")
		return
	}
	if err != nil {
		serverError(c, err)
		return
	}
	started := time.Now()
	res := h.scanCompany(c.Request.Context(), co)
	h.recordRun(c.Request.Context(), &co.ID, started, []ScanResult{res})
	status := http.StatusOK
	if res.Error != "" {
		status = http.StatusBadGateway
		if res.Provider == "" {
			status = http.StatusUnprocessableEntity
		}
	}
	c.JSON(status, gin.H{"data": res, "error": res.Error})
}

// ScanAll scans every company job board and runs every auto-run saved search.
func (h Handler) ScanAll(c *gin.Context) {
	if !h.requireDB(c) {
		return
	}
	res, err := h.scanEverything(c.Request.Context())
	if err != nil {
		serverError(c, err)
		return
	}
	if len(res.Results) == 0 && len(res.Searches) == 0 {
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": "nothing to scan yet — add a company with a supported careers URL or save a job search"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": res})
}

type ScanAllResult struct {
	RunID     int64           `json:"run_id"`
	Results   []ScanResult    `json:"results"`
	Searches  []SearchOutcome `json:"searches"`
	JobsFound int             `json:"jobs_found"`
	NewJobs   int             `json:"new_jobs"`
}

// scanEverything is shared by the "Scan everything" button and the auto-scan timer.
func (h Handler) scanEverything(ctx context.Context) (ScanAllResult, error) {
	out := ScanAllResult{Results: []ScanResult{}, Searches: []SearchOutcome{}}
	rows, err := h.DB.QueryContext(ctx, `SELECT id, name, careers_url FROM companies WHERE careers_url <> '' ORDER BY name`)
	if err != nil {
		return out, err
	}
	var companies []companyRef
	for rows.Next() {
		var co companyRef
		if err := rows.Scan(&co.ID, &co.Name, &co.CareersURL); err == nil {
			if _, err := connectors.Detect(co.CareersURL); err == nil {
				companies = append(companies, co)
			}
		}
	}
	rows.Close()

	if len(companies) > 0 {
		started := time.Now()
		results := make([]ScanResult, len(companies))
		sem := make(chan struct{}, 4)
		var wg sync.WaitGroup
		for i, co := range companies {
			wg.Add(1)
			go func(i int, co companyRef) {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				results[i] = h.scanCompany(ctx, co)
			}(i, co)
		}
		wg.Wait()
		out.RunID = h.recordRun(ctx, nil, started, results)
		out.Results = results
		for _, r := range results {
			out.JobsFound += r.JobsFound
			out.NewJobs += r.NewJobs
		}
	}

	searches, err := h.runSavedSearches(ctx, true)
	if err != nil {
		return out, err
	}
	out.Searches = searches
	for _, s := range searches {
		out.JobsFound += s.JobsFound
		out.NewJobs += s.NewJobs
	}
	return out, nil
}

// AutoScan runs scanEverything on a timer until ctx is cancelled.
func (h Handler) AutoScan(ctx context.Context, every time.Duration) {
	if h.DB == nil || every <= 0 {
		return
	}
	log.Printf("auto-scan enabled: every %s", every)
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			runCtx, cancel := context.WithTimeout(ctx, 15*time.Minute)
			res, err := h.scanEverything(runCtx)
			cancel()
			if err != nil {
				log.Printf("auto-scan failed: %v", err)
				continue
			}
			log.Printf("auto-scan: %d companies, %d searches, %d new jobs", len(res.Results), len(res.Searches), res.NewJobs)
		}
	}
}

type ScanRun struct {
	ID               int64   `json:"id"`
	Status           string  `json:"status"`
	CompanyName      *string `json:"company_name"`
	CompaniesScanned int     `json:"companies_scanned"`
	JobsFound        int     `json:"jobs_found"`
	ErrorMessage     string  `json:"error_message"`
	Details          string  `json:"details"`
	StartedAt        *string `json:"started_at"`
	FinishedAt       *string `json:"finished_at"`
	CreatedAt        string  `json:"created_at"`
}

func (h Handler) ListScanRuns(c *gin.Context) {
	if !h.requireDB(c) {
		return
	}
	rows, err := h.DB.QueryContext(c.Request.Context(), `
		SELECT r.id, r.status, COALESCE(co.name, NULLIF(r.label, '')), r.companies_scanned, r.jobs_found, r.error_message, r.details,
		       r.started_at, r.finished_at, r.created_at
		FROM scan_runs r LEFT JOIN companies co ON co.id = r.company_id
		ORDER BY r.created_at DESC LIMIT 25`)
	if err != nil {
		serverError(c, err)
		return
	}
	defer rows.Close()
	data := []ScanRun{}
	for rows.Next() {
		var r ScanRun
		var name sql.NullString
		var started, finished sql.NullTime
		var created time.Time
		if err := rows.Scan(&r.ID, &r.Status, &name, &r.CompaniesScanned, &r.JobsFound, &r.ErrorMessage, &r.Details,
			&started, &finished, &created); err != nil {
			serverError(c, err)
			return
		}
		if name.Valid {
			r.CompanyName = &name.String
		}
		r.StartedAt, r.FinishedAt, r.CreatedAt = nullTime(started), nullTime(finished), fmtTime(created)
		data = append(data, r)
	}
	c.JSON(http.StatusOK, gin.H{"data": data})
}
