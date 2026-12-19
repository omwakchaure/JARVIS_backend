package handlers

import (
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

var applicationStatuses = map[string]bool{"saved": true, "applied": true, "interviewing": true, "offer": true, "rejected": true, "withdrawn": true}

type Application struct {
	ID          int64   `json:"id"`
	JobID       int64   `json:"job_id"`
	JobTitle    string  `json:"job_title"`
	CompanyName string  `json:"company_name"`
	JobURL      string  `json:"job_url"`
	Location    string  `json:"location"`
	ResumeID    *int64  `json:"resume_id"`
	ResumeName  *string `json:"resume_name"`
	Status      string  `json:"status"`
	Notes       string  `json:"notes"`
	AppliedAt   *string `json:"applied_at"`
	CreatedAt   string  `json:"created_at"`
	UpdatedAt   string  `json:"updated_at"`
}

const applicationSelect = `
	SELECT a.id, a.job_id, j.title, j.company_name, j.source_url, j.location, a.resume_id, r.name,
	       a.status, a.notes, a.applied_at, a.created_at, a.updated_at
	FROM applications a
	JOIN jobs j ON j.id = a.job_id
	LEFT JOIN resumes r ON r.id = a.resume_id`

func scanApplication(row interface{ Scan(...any) error }) (Application, error) {
	var a Application
	var resumeID sql.NullInt64
	var resumeName sql.NullString
	var applied sql.NullTime
	var created, updated time.Time
	if err := row.Scan(&a.ID, &a.JobID, &a.JobTitle, &a.CompanyName, &a.JobURL, &a.Location, &resumeID, &resumeName,
		&a.Status, &a.Notes, &applied, &created, &updated); err != nil {
		return a, err
	}
	if resumeID.Valid {
		a.ResumeID = &resumeID.Int64
	}
	if resumeName.Valid {
		a.ResumeName = &resumeName.String
	}
	a.AppliedAt, a.CreatedAt, a.UpdatedAt = nullTime(applied), fmtTime(created), fmtTime(updated)
	return a, nil
}

func (h Handler) ListApplications(c *gin.Context) {
	if !h.requireDB(c) {
		return
	}
	rows, err := h.DB.QueryContext(c.Request.Context(), applicationSelect+` ORDER BY a.updated_at DESC LIMIT 500`)
	if err != nil {
		serverError(c, err)
		return
	}
	defer rows.Close()
	data := []Application{}
	for rows.Next() {
		a, err := scanApplication(rows)
		if err != nil {
			serverError(c, err)
			return
		}
		data = append(data, a)
	}
	c.JSON(http.StatusOK, gin.H{"data": data})
}

func (h Handler) loadApplication(c *gin.Context, id int64, status int) {
	a, err := scanApplication(h.DB.QueryRowContext(c.Request.Context(), applicationSelect+` WHERE a.id = $1`, id))
	if errors.Is(err, sql.ErrNoRows) {
		notFound(c, "application")
		return
	}
	if err != nil {
		serverError(c, err)
		return
	}
	c.JSON(status, gin.H{"data": a})
}

func (h Handler) CreateApplication(c *gin.Context) {
	if !h.requireDB(c) {
		return
	}
	var in struct {
		JobID    int64  `json:"job_id"`
		ResumeID *int64 `json:"resume_id"`
		Status   string `json:"status"`
		Notes    string `json:"notes"`
	}
	if err := c.ShouldBindJSON(&in); err != nil || in.JobID <= 0 {
		badRequest(c, "job_id is required")
		return
	}
	if in.Status == "" {
		in.Status = "saved"
	}
	if !applicationStatuses[in.Status] {
		badRequest(c, "invalid status")
		return
	}
	ctx := c.Request.Context()
	var existing int64
	if err := h.DB.QueryRowContext(ctx, `SELECT id FROM applications WHERE job_id = $1 LIMIT 1`, in.JobID).Scan(&existing); err == nil {
		c.JSON(http.StatusConflict, gin.H{"error": "this job is already in your tracker", "id": existing})
		return
	}
	var id int64
	err := h.DB.QueryRowContext(ctx, `
		INSERT INTO applications (job_id, resume_id, status, notes, applied_at)
		VALUES ($1, $2, $3, $4, CASE WHEN $3 = 'saved' THEN NULL ELSE NOW() END)
		RETURNING id`, in.JobID, in.ResumeID, in.Status, strings.TrimSpace(in.Notes)).Scan(&id)
	if isFKViolation(err) {
		badRequest(c, "job or resume does not exist")
		return
	}
	if err != nil {
		serverError(c, err)
		return
	}
	h.syncJobStatus(c, in.JobID, in.Status)
	h.loadApplication(c, id, http.StatusCreated)
}

func (h Handler) syncJobStatus(c *gin.Context, jobID int64, appStatus string) {
	jobStatus := "interested"
	if appStatus != "saved" {
		jobStatus = "applied"
	}
	_, _ = h.DB.ExecContext(c.Request.Context(), `UPDATE jobs SET status = $2 WHERE id = $1 AND status <> 'archived'`, jobID, jobStatus)
}

func (h Handler) UpdateApplication(c *gin.Context) {
	if !h.requireDB(c) {
		return
	}
	id, ok := parseID(c)
	if !ok {
		return
	}
	var in struct {
		Status      *string `json:"status"`
		Notes       *string `json:"notes"`
		ResumeID    *int64  `json:"resume_id"`
		ClearResume bool    `json:"clear_resume"`
	}
	if err := c.ShouldBindJSON(&in); err != nil {
		badRequest(c, "invalid JSON body")
		return
	}
	if in.Status != nil && !applicationStatuses[*in.Status] {
		badRequest(c, "invalid status")
		return
	}
	var jobID int64
	err := h.DB.QueryRowContext(c.Request.Context(), `
		UPDATE applications SET
			status = COALESCE($2, status),
			notes = COALESCE($3, notes),
			resume_id = CASE WHEN $5 THEN NULL ELSE COALESCE($4, resume_id) END,
			applied_at = CASE WHEN applied_at IS NULL AND COALESCE($2, status) NOT IN ('saved') THEN NOW() ELSE applied_at END,
			updated_at = NOW()
		WHERE id = $1 RETURNING job_id`, id, in.Status, in.Notes, in.ResumeID, in.ClearResume).Scan(&jobID)
	if errors.Is(err, sql.ErrNoRows) {
		notFound(c, "application")
		return
	}
	if isFKViolation(err) {
		badRequest(c, "resume does not exist")
		return
	}
	if err != nil {
		serverError(c, err)
		return
	}
	if in.Status != nil {
		h.syncJobStatus(c, jobID, *in.Status)
	}
	h.loadApplication(c, id, http.StatusOK)
}

func (h Handler) DeleteApplication(c *gin.Context) {
	if !h.requireDB(c) {
		return
	}
	id, ok := parseID(c)
	if !ok {
		return
	}
	res, err := h.DB.ExecContext(c.Request.Context(), `DELETE FROM applications WHERE id = $1`, id)
	if err != nil {
		serverError(c, err)
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		notFound(c, "application")
		return
	}
	c.Status(http.StatusNoContent)
}
