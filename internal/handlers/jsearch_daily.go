package handlers

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"jarvis/backend/internal/connectors"
	"jarvis/backend/internal/jobfit"
)

const jsearchDailyLabel = "Daily resume matches"

var dailyJSearchRoles = []string{
	"software developer", "full stack developer", "frontend developer", "backend developer",
}

// AutoJSearchDaily runs the daily JSearch import at 11:00 in the supplied location.
// If the API starts after 11:00 and no run exists for the day, it catches up immediately.
func (h Handler) AutoDailyJobFeedScan(ctx context.Context, location *time.Location) {
	if h.DB == nil || h.Fetcher == nil || h.Fetcher.Keys.JSearchAPIKey == "" {
		return
	}
	if location == nil {
		location = time.UTC
	}
	log.Printf("daily job feeds enabled: 11:00 %s; four JSearch pages per day", location)
	for {
		now := time.Now().In(location)
		target := time.Date(now.Year(), now.Month(), now.Day(), 11, 0, 0, 0, location)
		if !now.Before(target) {
			if h.jsearchRanToday(ctx, now) {
				target = target.AddDate(0, 0, 1)
			} else {
				target = now
			}
		}
		wait := time.Until(target)
		if wait > 0 {
			timer := time.NewTimer(wait)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
		}
		if err := h.runDailyJSearch(ctx, location); err != nil {
			log.Printf("daily JSearch failed: %v", err)
		}
	}
}

func (h Handler) jsearchRanToday(ctx context.Context, now time.Time) bool {
	start := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	end := start.AddDate(0, 0, 1)
	var found bool
	err := h.DB.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM scan_runs WHERE label=$1 AND started_at >= $2 AND started_at < $3)`, jsearchDailyLabel, start, end).Scan(&found)
	return err == nil && found
}

func (h Handler) runDailyJSearch(parent context.Context, location *time.Location) error {
	if h.DB == nil {
		return fmt.Errorf("database is unavailable")
	}
	started := time.Now().In(location)
	ids := map[int64]bool{}
	found, newJobs := 0, 0
	var errs []string
	for _, source := range []string{"jsearch", "himalayas"} {
		for _, role := range dailyJSearchRoles {
			ctx, cancel := context.WithTimeout(parent, 75*time.Second)
			out := h.runSearch(ctx, connectors.Query{Keywords: role, Location: "India", DatePosted: "3days", NumPages: 1}, []string{source}, nil)
			cancel()
			found += out.JobsFound
			newJobs += out.NewJobs
			for _, id := range out.jobIDs {
				ids[id] = true
			}
			for _, result := range out.Results {
				if result.Error != "" {
					errs = append(errs, source+" / "+role+": "+result.Error)
				}
			}
		}
	}
	jobIDs := make([]int64, 0, len(ids))
	for id := range ids {
		jobIDs = append(jobIDs, id)
	}
	sort.Slice(jobIDs, func(i, j int) bool { return jobIDs[i] < jobIDs[j] })
	details, _ := json.Marshal(jobIDs)
	status := "succeeded"
	if len(errs) == len(dailyJSearchRoles) {
		status = "failed"
	} else if len(errs) > 0 {
		status = "partial"
	}
	_, err := h.DB.ExecContext(parent, `
		INSERT INTO scan_runs (status, started_at, finished_at, companies_scanned, jobs_found, error_message, details, label)
		VALUES ($1, $2, NOW(), 0, $3, $4, $5, $6)`, status, started, found, strings.Join(errs, "\n"), string(details), jsearchDailyLabel)
	if err != nil {
		return err
	}
	log.Printf("daily JSearch complete: %d fetched, %d new, %d unique jobs", found, newJobs, len(jobIDs))
	return nil
}

// RefreshDailyJobFeeds fetches the daily job feeds on demand.
func (h Handler) RefreshDailyJobFeeds(c *gin.Context) {
	if !h.requireDB(c) {
		return
	}
	if h.Fetcher == nil {
		serverError(c, fmt.Errorf("job feeds are unavailable"))
		return
	}
	location, err := time.LoadLocation("Asia/Kolkata")
	if err != nil {
		location = time.FixedZone("IST", 5*60*60+30*60)
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Minute)
	defer cancel()
	if err := h.runDailyJSearch(ctx, location); err != nil {
		serverError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

type dailyResumeMatch struct {
	ResumeID int64  `json:"resume_id"`
	Name     string `json:"name"`
	Score    int    `json:"score"`
}
type dailyJSearchJob struct {
	Job
	BestScore int                `json:"best_score"`
	Matches   []dailyResumeMatch `json:"matched_resumes"`
}

// JSearchDailyMatches returns today's imported jobs that score above 60 for at least one resume.
func (h Handler) JSearchDailyMatches(c *gin.Context) {
	if !h.requireDB(c) {
		return
	}
	source := strings.ToLower(strings.TrimSpace(c.Query("source")))
	if source != "jsearch" && source != "himalayas" {
		badRequest(c, "source must be jsearch or himalayas")
		return
	}
	location, err := time.LoadLocation("Asia/Kolkata")
	if err != nil {
		location = time.FixedZone("IST", 5*60*60+30*60)
	}
	now := time.Now().In(location)
	start := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, location)
	var runAt sql.NullTime
	var details string
	err = h.DB.QueryRowContext(c.Request.Context(), `SELECT started_at, details FROM scan_runs WHERE label=$1 AND started_at >= $2 AND started_at < $3 AND status IN ('succeeded','partial') ORDER BY started_at DESC LIMIT 1`, jsearchDailyLabel, start, start.AddDate(0, 0, 1)).Scan(&runAt, &details)
	if err == sql.ErrNoRows {
		c.JSON(http.StatusOK, gin.H{"data": gin.H{"date": start.Format("2006-01-02"), "run_at": nil, "jobs": []dailyJSearchJob{}}})
		return
	}
	if err != nil {
		serverError(c, err)
		return
	}
	var ids []int64
	if err := json.Unmarshal([]byte(details), &ids); err != nil {
		serverError(c, err)
		return
	}
	if len(ids) == 0 {
		c.JSON(http.StatusOK, gin.H{"data": gin.H{"date": start.Format("2006-01-02"), "run_at": nullTime(runAt), "jobs": []dailyJSearchJob{}}})
		return
	}

	rows, err := h.DB.QueryContext(c.Request.Context(), `SELECT id, name, resume_type, text_content FROM resumes WHERE text_content IS NOT NULL ORDER BY is_active DESC, updated_at DESC`)
	if err != nil {
		serverError(c, err)
		return
	}
	type profile struct {
		id               int64
		name, kind, text string
		fit              jobfit.Profile
	}
	profiles := []profile{}
	for rows.Next() {
		var p profile
		if err := rows.Scan(&p.id, &p.name, &p.kind, &p.text); err != nil {
			rows.Close()
			serverError(c, err)
			return
		}
		p.fit = jobfit.NewProfile(p.text, p.kind)
		profiles = append(profiles, p)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		serverError(c, err)
		return
	}
	rows.Close()
	if len(profiles) == 0 {
		c.JSON(http.StatusOK, gin.H{"data": gin.H{"date": start.Format("2006-01-02"), "run_at": nullTime(runAt), "jobs": []dailyJSearchJob{}}})
		return
	}

	idSet := map[int64]bool{}
	for _, id := range ids {
		idSet[id] = true
	}
	jobs := []dailyJSearchJob{}
	jobRows, err := h.DB.QueryContext(c.Request.Context(), `SELECT `+jobColumns+`, j.description FROM jobs j WHERE j.id = ANY($1) ORDER BY COALESCE(j.posted_at,j.created_at) DESC, j.id DESC`, ids)
	if err != nil {
		serverError(c, err)
		return
	}
	for jobRows.Next() {
		var desc string
		j, err := scanJob(jobRows, &desc)
		if err != nil {
			jobRows.Close()
			serverError(c, err)
			return
		}
		if !idSet[j.ID] || j.SourceName != "feed:"+source {
			continue
		}
		matches := []dailyResumeMatch{}
		best := 0
		for _, p := range profiles {
			fit := jobfit.Evaluate(p.fit, fitJob(j, desc))
			if fit.Blocker == "" && fit.Score > 60 {
				matches = append(matches, dailyResumeMatch{ResumeID: p.id, Name: p.name, Score: fit.Score})
				if fit.Score > best {
					best = fit.Score
				}
			}
		}
		if len(matches) > 0 {
			jobs = append(jobs, dailyJSearchJob{Job: j, BestScore: best, Matches: matches})
		}
	}
	if err := jobRows.Err(); err != nil {
		jobRows.Close()
		serverError(c, err)
		return
	}
	jobRows.Close()
	sort.SliceStable(jobs, func(i, j int) bool { return jobs[i].BestScore > jobs[j].BestScore })
	c.JSON(http.StatusOK, gin.H{"data": gin.H{"date": start.Format("2006-01-02"), "run_at": nullTime(runAt), "jobs": jobs}})
}
