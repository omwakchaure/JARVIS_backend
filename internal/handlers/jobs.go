package handlers

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"jarvis/backend/internal/jobfit"
)

var jobStatuses = map[string]bool{"discovered": true, "interested": true, "applied": true, "ignored": true, "archived": true}

type Job struct {
	ID             int64   `json:"id"`
	CompanyID      *int64  `json:"company_id"`
	Title          string  `json:"title"`
	CompanyName    string  `json:"company_name"`
	Location       string  `json:"location"`
	EmploymentType string  `json:"employment_type"`
	SourceName     string  `json:"source_name"`
	SourceURL      string  `json:"source_url"`
	Via            string  `json:"via"`
	Salary         string  `json:"salary"`
	ContactEmail   string  `json:"contact_email"`
	ContactPhone   string  `json:"contact_phone"`
	IsRemote       bool    `json:"is_remote"`
	Status         string  `json:"status"`
	PostedAt       *string `json:"posted_at"`
	Description    *string `json:"description,omitempty"`
	HasApplication bool    `json:"has_application"`
	CreatedAt      string  `json:"created_at"`
}

const jobColumns = `j.id, j.company_id, j.title, j.company_name, j.location, j.employment_type, j.source_name,
	j.source_url, j.via, j.salary, j.contact_email, j.contact_phone, j.is_remote, j.status, j.posted_at, j.created_at,
	EXISTS (SELECT 1 FROM applications a WHERE a.job_id = j.id)`

var jobEmailRE = regexp.MustCompile(`(?i)[a-z0-9._%+\-]+@[a-z0-9.\-]+\.[a-z]{2,}`)
var jobPhoneRE = regexp.MustCompile(`(?:\+?\d[\d ()\-.]{7,}\d)`)

func extractJobContacts(text string) (string, string) {
	email := strings.TrimRight(jobEmailRE.FindString(text), ".,;:)")
	phone := strings.TrimSpace(jobPhoneRE.FindString(text))
	return email, phone
}

func scanJob(row interface{ Scan(...any) error }, extra ...any) (Job, error) {
	var j Job
	var companyID sql.NullInt64
	var posted sql.NullTime
	var created time.Time
	dest := append([]any{&j.ID, &companyID, &j.Title, &j.CompanyName, &j.Location, &j.EmploymentType, &j.SourceName,
		&j.SourceURL, &j.Via, &j.Salary, &j.ContactEmail, &j.ContactPhone, &j.IsRemote, &j.Status, &posted, &created, &j.HasApplication}, extra...)
	if err := row.Scan(dest...); err != nil {
		return j, err
	}
	if companyID.Valid {
		j.CompanyID = &companyID.Int64
	}
	j.PostedAt, j.CreatedAt = nullTime(posted), fmtTime(created)
	return j, nil
}

// ListJobs supports ?q=, ?status=, ?company_id=, ?remote=1, ?source=, ?limit=, ?offset=.
// source: "boards" (company job boards), "feeds" (keyword feeds), "manual", or a feed ID such as "remotive".
func (h Handler) ListJobs(c *gin.Context) {
	if !h.requireDB(c) {
		return
	}
	var where []string
	var args []any
	arg := func(v any) string {
		args = append(args, v)
		return fmt.Sprintf("$%d", len(args))
	}
	if q := strings.TrimSpace(c.Query("q")); q != "" {
		p := arg("%" + q + "%")
		where = append(where, fmt.Sprintf("(j.title ILIKE %s OR j.company_name ILIKE %s OR j.location ILIKE %s OR j.via ILIKE %s)", p, p, p, p))
	}
	if s := c.Query("status"); s != "" && s != "all" {
		where = append(where, "j.status = "+arg(s))
	} else if s == "" {
		where = append(where, "j.status NOT IN ('ignored','archived')")
	}
	if cid := c.Query("company_id"); cid != "" {
		where = append(where, "j.company_id = "+arg(clampInt(cid, 0, 0, 1<<31-1)))
	}
	if c.Query("remote") == "1" {
		where = append(where, "(j.is_remote OR j.location ILIKE '%remote%')")
	}
	if c.Query("india") == "1" { // jobs you added yourself always show
		where = append(where, "(j.location ~* "+arg(jobfit.IndiaPattern())+" AND j.location !~ '[+][0-9]+ more' OR j.salary ILIKE '%INR%' OR j.salary LIKE '%₹%' OR j.source_name = 'manual')")
	}
	switch src := strings.TrimSpace(c.Query("source")); src {
	case "":
	case "boards":
		where = append(where, "j.source_name NOT LIKE 'feed:%' AND j.source_name <> 'manual'")
	case "feeds":
		where = append(where, "j.source_name LIKE 'feed:%'")
	case "manual":
		where = append(where, "j.source_name = 'manual'")
	default:
		where = append(where, "j.source_name = "+arg("feed:"+src))
	}
	clause := ""
	if len(where) > 0 {
		clause = "WHERE " + strings.Join(where, " AND ")
	}
	var total int64
	if err := h.DB.QueryRowContext(c.Request.Context(), "SELECT COUNT(*) FROM jobs j "+clause, args...).Scan(&total); err != nil {
		serverError(c, err)
		return
	}
	limit := clampInt(c.Query("limit"), 50, 1, 200)
	offset := clampInt(c.Query("offset"), 0, 0, 1<<30)
	query := "SELECT " + jobColumns + " FROM jobs j " + clause +
		fmt.Sprintf(" ORDER BY COALESCE(j.posted_at, j.created_at) DESC, j.id DESC LIMIT %s OFFSET %s", arg(limit), arg(offset))
	rows, err := h.DB.QueryContext(c.Request.Context(), query, args...)
	if err != nil {
		serverError(c, err)
		return
	}
	defer rows.Close()
	data := []Job{}
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			serverError(c, err)
			return
		}
		data = append(data, j)
	}
	c.JSON(http.StatusOK, gin.H{"data": data, "total": total, "limit": limit, "offset": offset})
}

func (h Handler) loadJob(c *gin.Context, id int64) (Job, bool) {
	var desc string
	j, err := scanJob(h.DB.QueryRowContext(c.Request.Context(), "SELECT "+jobColumns+", j.description FROM jobs j WHERE j.id = $1", id), &desc)
	if errors.Is(err, sql.ErrNoRows) {
		notFound(c, "job")
		return j, false
	}
	if err != nil {
		serverError(c, err)
		return j, false
	}
	j.Description = &desc
	return j, true
}

func (h Handler) GetJob(c *gin.Context) {
	if !h.requireDB(c) {
		return
	}
	id, ok := parseID(c)
	if !ok {
		return
	}
	if j, ok := h.loadJob(c, id); ok {
		c.JSON(http.StatusOK, gin.H{"data": j})
	}
}

// CreateJob adds a job manually (e.g. pasted from LinkedIn).
func (h Handler) CreateJob(c *gin.Context) {
	if !h.requireDB(c) {
		return
	}
	var in struct {
		Title          string `json:"title"`
		CompanyName    string `json:"company_name"`
		Location       string `json:"location"`
		EmploymentType string `json:"employment_type"`
		SourceURL      string `json:"source_url"`
		Description    string `json:"description"`
	}
	if err := c.ShouldBindJSON(&in); err != nil {
		badRequest(c, "invalid JSON body")
		return
	}
	in.Title, in.CompanyName = strings.TrimSpace(in.Title), strings.TrimSpace(in.CompanyName)
	if in.Title == "" || in.CompanyName == "" {
		badRequest(c, "title and company_name are required")
		return
	}
	var id int64
	email, phone := extractJobContacts(in.Description)
	err := h.DB.QueryRowContext(c.Request.Context(), `
		INSERT INTO jobs (company_id, title, company_name, location, employment_type, description, source_name, source_url, status, is_remote, contact_email, contact_phone)
		VALUES ((SELECT id FROM companies WHERE lower(name) = lower($2) LIMIT 1), $1, $2, $3, $4, $5, 'manual', $6, 'interested', $3 ILIKE '%remote%', $7, $8)
		RETURNING id`, in.Title, in.CompanyName, strings.TrimSpace(in.Location), strings.TrimSpace(in.EmploymentType),
		strings.TrimSpace(in.Description), strings.TrimSpace(in.SourceURL), email, phone).Scan(&id)
	if err != nil {
		serverError(c, err)
		return
	}
	if j, ok := h.loadJob(c, id); ok {
		c.JSON(http.StatusCreated, gin.H{"data": j})
	}
}

func (h Handler) UpdateJob(c *gin.Context) {
	if !h.requireDB(c) {
		return
	}
	id, ok := parseID(c)
	if !ok {
		return
	}
	var in struct {
		Status string `json:"status"`
	}
	if err := c.ShouldBindJSON(&in); err != nil || !jobStatuses[in.Status] {
		badRequest(c, "status must be one of discovered, interested, applied, ignored, archived")
		return
	}
	res, err := h.DB.ExecContext(c.Request.Context(), `UPDATE jobs SET status = $2 WHERE id = $1`, id, in.Status)
	if err != nil {
		serverError(c, err)
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		notFound(c, "job")
		return
	}
	if j, ok := h.loadJob(c, id); ok {
		c.JSON(http.StatusOK, gin.H{"data": j})
	}
}

func (h Handler) DeleteJob(c *gin.Context) {
	if !h.requireDB(c) {
		return
	}
	id, ok := parseID(c)
	if !ok {
		return
	}
	res, err := h.DB.ExecContext(c.Request.Context(), `DELETE FROM jobs WHERE id = $1`, id)
	if err != nil {
		serverError(c, err)
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		notFound(c, "job")
		return
	}
	c.Status(http.StatusNoContent)
}
