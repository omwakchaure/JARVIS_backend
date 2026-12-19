package handlers

import (
	"database/sql"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"jarvis/backend/internal/connectors"
)

type Company struct {
	ID            int64   `json:"id"`
	Name          string  `json:"name"`
	CareersURL    string  `json:"careers_url"`
	Provider      string  `json:"provider"`
	JobCount      int64   `json:"job_count"`
	LastScannedAt *string `json:"last_scanned_at"`
	CreatedAt     string  `json:"created_at"`
}

func withProvider(item *Company) {
	if src, err := connectors.Detect(item.CareersURL); err == nil {
		item.Provider = src.Provider
	}
}

func (h Handler) ListCompanies(c *gin.Context) {
	if !h.requireDB(c) {
		return
	}
	rows, err := h.DB.QueryContext(c.Request.Context(), `
		SELECT c.id, c.name, c.careers_url, c.last_scanned_at, c.created_at,
		       (SELECT COUNT(*) FROM jobs j WHERE j.company_id = c.id)
		FROM companies c
		ORDER BY c.name`)
	if err != nil {
		serverError(c, err)
		return
	}
	defer rows.Close()
	data := []Company{}
	for rows.Next() {
		var item Company
		var scanned sql.NullTime
		var created time.Time
		if err := rows.Scan(&item.ID, &item.Name, &item.CareersURL, &scanned, &created, &item.JobCount); err != nil {
			serverError(c, err)
			return
		}
		item.LastScannedAt, item.CreatedAt = nullTime(scanned), fmtTime(created)
		withProvider(&item)
		data = append(data, item)
	}
	if err := rows.Err(); err != nil {
		serverError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": data})
}

type companyInput struct {
	Name       string `json:"name"`
	CareersURL string `json:"careers_url"`
}

func (in *companyInput) validate() string {
	in.Name = strings.TrimSpace(in.Name)
	in.CareersURL = strings.TrimSpace(in.CareersURL)
	if in.Name == "" {
		return "name is required"
	}
	if len(in.Name) > 200 {
		return "name is too long"
	}
	if in.CareersURL != "" {
		raw := in.CareersURL
		if !strings.Contains(raw, "://") {
			raw = "https://" + raw
		}
		u, err := url.Parse(raw)
		if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
			return "careers_url must be a valid http(s) URL"
		}
		in.CareersURL = u.String()
	}
	return ""
}

func (h Handler) CreateCompany(c *gin.Context) {
	if !h.requireDB(c) {
		return
	}
	var input companyInput
	if err := c.ShouldBindJSON(&input); err != nil {
		badRequest(c, "invalid JSON body")
		return
	}
	if msg := input.validate(); msg != "" {
		badRequest(c, msg)
		return
	}
	var item Company
	var created time.Time
	err := h.DB.QueryRowContext(c.Request.Context(), `
		INSERT INTO companies (name, careers_url) VALUES ($1, $2)
		RETURNING id, name, careers_url, created_at`, input.Name, input.CareersURL).
		Scan(&item.ID, &item.Name, &item.CareersURL, &created)
	if isUniqueViolation(err) {
		c.JSON(http.StatusConflict, gin.H{"error": "a company with this name already exists"})
		return
	}
	if err != nil {
		serverError(c, err)
		return
	}
	item.CreatedAt = fmtTime(created)
	withProvider(&item)
	c.JSON(http.StatusCreated, gin.H{"data": item})
}

func (h Handler) UpdateCompany(c *gin.Context) {
	if !h.requireDB(c) {
		return
	}
	id, ok := parseID(c)
	if !ok {
		return
	}
	var input companyInput
	if err := c.ShouldBindJSON(&input); err != nil {
		badRequest(c, "invalid JSON body")
		return
	}
	if msg := input.validate(); msg != "" {
		badRequest(c, msg)
		return
	}
	var item Company
	var created time.Time
	err := h.DB.QueryRowContext(c.Request.Context(), `
		UPDATE companies SET name = $2, careers_url = $3, updated_at = NOW() WHERE id = $1
		RETURNING id, name, careers_url, created_at`, id, input.Name, input.CareersURL).
		Scan(&item.ID, &item.Name, &item.CareersURL, &created)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		notFound(c, "company")
		return
	case isUniqueViolation(err):
		c.JSON(http.StatusConflict, gin.H{"error": "a company with this name already exists"})
		return
	case err != nil:
		serverError(c, err)
		return
	}
	item.CreatedAt = fmtTime(created)
	withProvider(&item)
	c.JSON(http.StatusOK, gin.H{"data": item})
}

func (h Handler) DeleteCompany(c *gin.Context) {
	if !h.requireDB(c) {
		return
	}
	id, ok := parseID(c)
	if !ok {
		return
	}
	res, err := h.DB.ExecContext(c.Request.Context(), `DELETE FROM companies WHERE id = $1`, id)
	if err != nil {
		serverError(c, err)
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		notFound(c, "company")
		return
	}
	c.Status(http.StatusNoContent)
}
