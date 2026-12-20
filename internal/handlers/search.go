package handlers

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"jarvis/backend/internal/connectors"
)

// FeedResult is one source's outcome within a keyword search.
type FeedResult struct {
	Source     string `json:"source"`
	Label      string `json:"label"`
	Found      int    `json:"found"`
	New        int    `json:"new"`
	Duplicates int    `json:"duplicates"`
	Error      string `json:"error,omitempty"`
	NeedsKey   bool   `json:"needs_key,omitempty"`
	Millis     int64  `json:"ms"`
}

// SearchOutcome is the result of running a keyword search across feeds.
type SearchOutcome struct {
	SearchID  *int64       `json:"search_id,omitempty"`
	Label     string       `json:"label"`
	Results   []FeedResult `json:"results"`
	JobsFound int          `json:"jobs_found"`
	NewJobs   int          `json:"new_jobs"`
	RunID     int64        `json:"run_id"`
	jobIDs    []int64
}

// Sources lists the keyword feeds (and whether their keys are set) plus the company job boards.
func (h Handler) Sources(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"data": gin.H{"feeds": h.Fetcher.Feeds(), "boards": connectors.Providers}})
}

type searchInput struct {
	Keywords        string   `json:"keywords"`
	Location        string   `json:"location"`
	RemoteOnly      bool     `json:"remote_only"`
	Sources         []string `json:"sources"`
	DatePosted      string   `json:"date_posted"`
	JobRequirements string   `json:"job_requirements"`
	NumPages        int      `json:"num_pages"`
}

func (in *searchInput) normalize() error {
	in.Keywords, in.Location = strings.TrimSpace(in.Keywords), strings.TrimSpace(in.Location)
	if in.Keywords == "" {
		return errors.New("keywords are required, e.g. \"react developer\" or \"golang\"")
	}
	if len(in.Keywords) > 120 || len(in.Location) > 80 {
		return errors.New("keywords or location too long")
	}
	clean := in.Sources[:0]
	for _, s := range in.Sources {
		if s = strings.TrimSpace(strings.ToLower(s)); s != "" {
			clean = append(clean, s)
		}
	}
	in.Sources = clean
	if in.DatePosted == "" {
		in.DatePosted = "all"
	}
	switch in.DatePosted {
	case "all", "today", "3days", "week", "month":
	default:
		return errors.New("date_posted must be all, today, 3days, week, or month")
	}
	if in.NumPages == 0 {
		in.NumPages = 1
	}
	if in.NumPages < 1 || in.NumPages > 20 {
		return errors.New("num_pages must be between 1 and 20")
	}
	if in.JobRequirements != "" {
		for _, requirement := range strings.Split(in.JobRequirements, ",") {
			switch strings.TrimSpace(requirement) {
			case "under_3_years_experience", "more_than_3_years_experience", "no_experience", "no_degree":
			default:
				return errors.New("invalid job requirement")
			}
		}
	}
	return nil
}

func searchLabel(q connectors.Query) string {
	l := q.Keywords
	if q.Location != "" {
		l += " · " + q.Location
	}
	if q.RemoteOnly {
		l += " · remote"
	}
	return l
}

// Search runs a one-off keyword search across job feeds and stores what it finds.
func (h Handler) Search(c *gin.Context) {
	if !h.requireDB(c) {
		return
	}
	var in searchInput
	if err := c.ShouldBindJSON(&in); err != nil {
		badRequest(c, "invalid JSON body")
		return
	}
	if err := in.normalize(); err != nil {
		badRequest(c, err.Error())
		return
	}
	q := connectors.Query{Keywords: in.Keywords, Location: in.Location, RemoteOnly: in.RemoteOnly, DatePosted: in.DatePosted, JobRequirements: in.JobRequirements, NumPages: in.NumPages}
	out := h.runSearch(c.Request.Context(), q, in.Sources, nil)
	jobs, err := h.jobsByIDs(c.Request.Context(), out.jobIDs, 300)
	if err != nil {
		serverError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": gin.H{"outcome": out, "jobs": jobs}})
}

var nonAlnum = regexp.MustCompile(`[^a-z0-9]+`)

func dedupKey(title, company string) string {
	return strings.Trim(nonAlnum.ReplaceAllString(strings.ToLower(title), " "), " ") + "|" +
		strings.Trim(nonAlnum.ReplaceAllString(strings.ToLower(company), " "), " ")
}

// runSearch fetches every requested feed concurrently, de-duplicates postings across feeds
// (and against jobs already stored from other sources) and upserts them.
func (h Handler) runSearch(ctx context.Context, q connectors.Query, sources []string, searchID *int64) SearchOutcome {
	started := time.Now()
	out := SearchOutcome{SearchID: searchID, Label: searchLabel(q)}

	feedInfo := h.Fetcher.Feeds()
	want := map[string]bool{}
	for _, s := range sources {
		want[s] = true
	}
	var ids []string
	for _, f := range feedInfo {
		if len(want) == 0 && !f.Enabled {
			continue // default = every feed that can run
		}
		if len(want) == 0 || want[f.ID] {
			ids = append(ids, f.ID)
		}
	}

	results := make([]FeedResult, len(ids))
	postings := make([][]connectors.Posting, len(ids))
	var wg sync.WaitGroup
	for i, id := range ids {
		wg.Add(1)
		go func(i int, id string) {
			defer wg.Done()
			t0 := time.Now()
			fctx, cancel := context.WithTimeout(ctx, 40*time.Second)
			defer cancel()
			res := FeedResult{Source: id, Label: connectors.FeedLabel(id)}
			p, err := h.Fetcher.SearchFeed(fctx, id, q)
			if err != nil {
				res.Error = err.Error()
				res.NeedsKey = errors.Is(err, connectors.ErrFeedDisabled)
			}
			res.Found = len(p)
			res.Millis = time.Since(t0).Milliseconds()
			results[i], postings[i] = res, p
		}(i, id)
	}
	wg.Wait()

	// Cross-feed de-duplication within this run (feed order = priority).
	seen := map[string]bool{}
	for i := range postings {
		kept := postings[i][:0]
		for _, p := range postings[i] {
			k := dedupKey(p.Title, p.Company)
			if seen[k] {
				results[i].Duplicates++
				continue
			}
			seen[k] = true
			kept = append(kept, p)
		}
		postings[i] = kept
	}

	if err := h.storePostings(ctx, ids, postings, results, &out); err != nil {
		log.Printf("search %q: %v", out.Label, err)
		for i := range results {
			if results[i].Error == "" && results[i].Found > 0 {
				results[i].Error = "database error while saving jobs"
			}
		}
	}
	out.Results = results
	for _, r := range results {
		out.JobsFound += r.Found
		out.NewJobs += r.New
	}

	// History.
	var details, errs []string
	failed := 0
	for _, r := range results {
		if r.Error != "" {
			failed++
			errs = append(errs, r.Label+": "+r.Error)
			details = append(details, r.Label+" — "+r.Error)
		} else {
			details = append(details, fmt.Sprintf("%s — %d jobs (%d new)", r.Label, r.Found, r.New))
		}
	}
	status := "succeeded"
	if failed == len(results) && len(results) > 0 {
		status = "failed"
	} else if failed > 0 {
		status = "partial"
	}
	_ = h.DB.QueryRowContext(ctx, `
		INSERT INTO scan_runs (status, started_at, finished_at, companies_scanned, jobs_found, error_message, search_id, details, label)
		VALUES ($1, $2, NOW(), $3, $4, $5, $6, $7, $8) RETURNING id`,
		status, started, len(results), out.NewJobs, strings.Join(errs, "\n"), searchID, strings.Join(details, "\n"),
		"Search: "+out.Label).Scan(&out.RunID)
	if searchID != nil {
		_, _ = h.DB.ExecContext(ctx, `UPDATE job_searches SET last_run_at = NOW(), last_found = $2, last_new = $3 WHERE id = $1`,
			*searchID, out.JobsFound, out.NewJobs)
	}
	return out
}

func (h Handler) storePostings(ctx context.Context, ids []string, postings [][]connectors.Posting, results []FeedResult, out *SearchOutcome) error {
	var titles []string
	for _, ps := range postings {
		for _, p := range ps {
			titles = append(titles, strings.ToLower(p.Title))
		}
	}
	if len(titles) == 0 {
		return nil
	}
	// Jobs already stored from a *different* source (e.g. the company's own board) are not re-added.
	type ref struct {
		source, ext string
		id          int64
	}
	existing := map[string]ref{}
	rows, err := h.DB.QueryContext(ctx, `SELECT id, title, company_name, source_name, COALESCE(external_id, '') FROM jobs WHERE lower(title) = ANY($1)`, titles)
	if err != nil {
		return err
	}
	for rows.Next() {
		var id int64
		var t, co, src, ext string
		if err := rows.Scan(&id, &t, &co, &src, &ext); err == nil {
			existing[dedupKey(t, co)] = ref{source: src, ext: ext, id: id}
		}
	}
	rows.Close()

	tx, err := h.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.PrepareContext(ctx, `
		INSERT INTO jobs (company_id, external_id, title, company_name, location, employment_type, description,
		                  source_name, source_url, posted_at, via, salary, is_remote, contact_email, contact_phone)
		VALUES ((SELECT id FROM companies WHERE lower(name) = lower($3) LIMIT 1), $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)
		ON CONFLICT (source_name, external_id) DO UPDATE SET
			title = EXCLUDED.title, company_name = EXCLUDED.company_name, location = EXCLUDED.location,
			employment_type = EXCLUDED.employment_type,
			description = CASE WHEN EXCLUDED.description <> '' THEN EXCLUDED.description ELSE jobs.description END,
			source_url = EXCLUDED.source_url, posted_at = COALESCE(EXCLUDED.posted_at, jobs.posted_at),
			via = EXCLUDED.via, salary = EXCLUDED.salary, is_remote = EXCLUDED.is_remote,
			contact_email = CASE WHEN EXCLUDED.contact_email <> '' THEN EXCLUDED.contact_email ELSE jobs.contact_email END,
			contact_phone = CASE WHEN EXCLUDED.contact_phone <> '' THEN EXCLUDED.contact_phone ELSE jobs.contact_phone END
		RETURNING id, (xmax = 0)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for i, ps := range postings {
		source := "feed:" + ids[i]
		for _, p := range ps {
			if r, ok := existing[dedupKey(p.Title, p.Company)]; ok && (r.source != source || r.ext != p.ExternalID) {
				results[i].Duplicates++
				out.jobIDs = append(out.jobIDs, r.id)
				continue
			}
			company := strings.TrimSpace(p.Company)
			if company == "" {
				company = "Unknown company"
			}
			email, phone := extractJobContacts(p.Description)
			var id int64
			var inserted bool
			if err := stmt.QueryRowContext(ctx, p.ExternalID, truncate(p.Title, 300), company, truncate(p.Location, 300),
				truncate(p.EmploymentType, 100), p.Description, source, p.URL, p.PostedAt, truncate(p.Via, 80),
				truncate(p.Salary, 120), p.Remote, email, phone).Scan(&id, &inserted); err != nil {
				return err
			}
			out.jobIDs = append(out.jobIDs, id)
			if inserted {
				results[i].New++
			}
		}
	}
	return tx.Commit()
}

func truncate(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) { // don't split a UTF-8 rune
		n--
	}
	return strings.TrimRight(s[:n], " ")
}

func (h Handler) jobsByIDs(ctx context.Context, ids []int64, limit int) ([]Job, error) {
	jobs := []Job{}
	if len(ids) == 0 {
		return jobs, nil
	}
	rows, err := h.DB.QueryContext(ctx, "SELECT "+jobColumns+` FROM jobs j WHERE j.id = ANY($1)
		ORDER BY COALESCE(j.posted_at, j.created_at) DESC, j.id DESC LIMIT $2`, ids, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			return nil, err
		}
		jobs = append(jobs, j)
	}
	return jobs, rows.Err()
}

// ---------------------------------------------------------------- saved searches

type SavedSearch struct {
	ID              int64    `json:"id"`
	Name            string   `json:"name"`
	Keywords        string   `json:"keywords"`
	Location        string   `json:"location"`
	RemoteOnly      bool     `json:"remote_only"`
	Sources         []string `json:"sources"`
	DatePosted      string   `json:"date_posted"`
	JobRequirements string   `json:"job_requirements"`
	NumPages        int      `json:"num_pages"`
	AutoRun         bool     `json:"auto_run"`
	LastRunAt       *string  `json:"last_run_at"`
	LastFound       int      `json:"last_found"`
	LastNew         int      `json:"last_new"`
	CreatedAt       string   `json:"created_at"`
}

const savedSearchColumns = `id, name, keywords, location, remote_only, sources, auto_run, last_run_at, last_found, last_new, created_at`

func scanSavedSearch(row interface{ Scan(...any) error }) (SavedSearch, error) {
	var s SavedSearch
	var sources string
	var last sql.NullTime
	var created time.Time
	if err := row.Scan(&s.ID, &s.Name, &s.Keywords, &s.Location, &s.RemoteOnly, &sources, &s.AutoRun, &last,
		&s.LastFound, &s.LastNew, &created); err != nil {
		return s, err
	}
	s.Sources = []string{}
	for _, src := range strings.Split(sources, ",") {
		if src = strings.TrimSpace(src); src != "" {
			s.Sources = append(s.Sources, src)
		}
	}
	s.LastRunAt, s.CreatedAt = nullTime(last), fmtTime(created)
	return s, nil
}

func (s SavedSearch) query() connectors.Query {
	return connectors.Query{Keywords: s.Keywords, Location: s.Location, RemoteOnly: s.RemoteOnly}
}

func (h Handler) loadSavedSearches(ctx context.Context, onlyAuto bool) ([]SavedSearch, error) {
	q := "SELECT " + savedSearchColumns + " FROM job_searches"
	if onlyAuto {
		q += " WHERE auto_run"
	}
	rows, err := h.DB.QueryContext(ctx, q+" ORDER BY created_at")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []SavedSearch{}
	for rows.Next() {
		s, err := scanSavedSearch(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, s)
	}
	return list, rows.Err()
}

func (h Handler) ListSavedSearches(c *gin.Context) {
	if !h.requireDB(c) {
		return
	}
	list, err := h.loadSavedSearches(c.Request.Context(), false)
	if err != nil {
		serverError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": list})
}

func (h Handler) CreateSavedSearch(c *gin.Context) {
	if !h.requireDB(c) {
		return
	}
	var in struct {
		searchInput
		Name    string `json:"name"`
		AutoRun *bool  `json:"auto_run"`
	}
	if err := c.ShouldBindJSON(&in); err != nil {
		badRequest(c, "invalid JSON body")
		return
	}
	if err := in.normalize(); err != nil {
		badRequest(c, err.Error())
		return
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = searchLabel(connectors.Query{Keywords: in.Keywords, Location: in.Location, RemoteOnly: in.RemoteOnly})
	}
	auto := in.AutoRun == nil || *in.AutoRun
	s, err := scanSavedSearch(h.DB.QueryRowContext(c.Request.Context(), `
		INSERT INTO job_searches (name, keywords, location, remote_only, sources, auto_run)
		VALUES ($1, $2, $3, $4, $5, $6) RETURNING `+savedSearchColumns,
		truncate(name, 120), in.Keywords, in.Location, in.RemoteOnly, strings.Join(in.Sources, ","), auto))
	if err != nil {
		serverError(c, err)
		return
	}
	c.JSON(http.StatusCreated, gin.H{"data": s})
}

func (h Handler) UpdateSavedSearch(c *gin.Context) {
	if !h.requireDB(c) {
		return
	}
	id, ok := parseID(c)
	if !ok {
		return
	}
	var in struct {
		Name       *string   `json:"name"`
		Keywords   *string   `json:"keywords"`
		Location   *string   `json:"location"`
		RemoteOnly *bool     `json:"remote_only"`
		Sources    *[]string `json:"sources"`
		AutoRun    *bool     `json:"auto_run"`
	}
	if err := c.ShouldBindJSON(&in); err != nil {
		badRequest(c, "invalid JSON body")
		return
	}
	if in.Keywords != nil && strings.TrimSpace(*in.Keywords) == "" {
		badRequest(c, "keywords can't be empty")
		return
	}
	var sources *string
	if in.Sources != nil {
		s := strings.ToLower(strings.Join(*in.Sources, ","))
		sources = &s
	}
	trim := func(p *string) *string {
		if p == nil {
			return nil
		}
		v := strings.TrimSpace(*p)
		return &v
	}
	s, err := scanSavedSearch(h.DB.QueryRowContext(c.Request.Context(), `
		UPDATE job_searches SET
			name = COALESCE(NULLIF($2, ''), name), keywords = COALESCE($3, keywords), location = COALESCE($4, location),
			remote_only = COALESCE($5, remote_only), sources = COALESCE($6, sources), auto_run = COALESCE($7, auto_run)
		WHERE id = $1 RETURNING `+savedSearchColumns,
		id, trim(in.Name), trim(in.Keywords), trim(in.Location), in.RemoteOnly, sources, in.AutoRun))
	if errors.Is(err, sql.ErrNoRows) {
		notFound(c, "saved search")
		return
	}
	if err != nil {
		serverError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": s})
}

func (h Handler) DeleteSavedSearch(c *gin.Context) {
	if !h.requireDB(c) {
		return
	}
	id, ok := parseID(c)
	if !ok {
		return
	}
	res, err := h.DB.ExecContext(c.Request.Context(), `DELETE FROM job_searches WHERE id = $1`, id)
	if err != nil {
		serverError(c, err)
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		notFound(c, "saved search")
		return
	}
	c.Status(http.StatusNoContent)
}

// RunSavedSearch runs one saved search now.
func (h Handler) RunSavedSearch(c *gin.Context) {
	if !h.requireDB(c) {
		return
	}
	id, ok := parseID(c)
	if !ok {
		return
	}
	s, err := scanSavedSearch(h.DB.QueryRowContext(c.Request.Context(), "SELECT "+savedSearchColumns+" FROM job_searches WHERE id = $1", id))
	if errors.Is(err, sql.ErrNoRows) {
		notFound(c, "saved search")
		return
	}
	if err != nil {
		serverError(c, err)
		return
	}
	out := h.runSearch(c.Request.Context(), s.query(), s.Sources, &s.ID)
	jobs, err := h.jobsByIDs(c.Request.Context(), out.jobIDs, 300)
	if err != nil {
		serverError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": gin.H{"outcome": out, "jobs": jobs}})
}

// runSavedSearches runs saved searches one after another (feeds inside each run in parallel),
// which keeps us polite to the free APIs.
func (h Handler) runSavedSearches(ctx context.Context, onlyAuto bool) ([]SearchOutcome, error) {
	list, err := h.loadSavedSearches(ctx, onlyAuto)
	if err != nil {
		return nil, err
	}
	outs := make([]SearchOutcome, 0, len(list))
	for _, s := range list {
		s := s
		outs = append(outs, h.runSearch(ctx, s.query(), s.Sources, &s.ID))
	}
	sort.SliceStable(outs, func(i, j int) bool { return outs[i].NewJobs > outs[j].NewJobs })
	return outs, nil
}
