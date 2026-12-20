package handlers

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/mail"
	"os"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"jarvis/backend/internal/resume"
)

type emailApplicationInput struct {
	CompanyName    string `json:"company_name"`
	ContactEmail   string `json:"contact_email"`
	JobTitle       string `json:"job_title"`
	JobDescription string `json:"job_description"`
	Location       string `json:"location"`
	ApplicationURL string `json:"application_url"`
}

type emailApplication struct {
	ID             int64      `json:"id"`
	CompanyName    string     `json:"company_name"`
	ContactEmail   string     `json:"contact_email"`
	JobTitle       string     `json:"job_title"`
	JobDescription string     `json:"job_description"`
	Location       string     `json:"location"`
	ApplicationURL string     `json:"application_url"`
	ResumeID       *int64     `json:"resume_id"`
	ResumeName     string     `json:"resume_name"`
	ResumeFileName string     `json:"resume_file_name"`
	MatchScore     int        `json:"match_score"`
	EmailSubject   string     `json:"email_subject"`
	EmailBody      string     `json:"email_body"`
	Status         string     `json:"status"`
	ProviderError  string     `json:"provider_error"`
	SentAt         *time.Time `json:"sent_at"`
	CreatedAt      time.Time  `json:"created_at"`
}

func (h Handler) ListEmailApplications(c *gin.Context) {
	if !h.requireDB(c) {
		return
	}
	rows, err := h.DB.QueryContext(c.Request.Context(), `SELECT e.id,e.company_name,e.contact_email,e.job_title,e.job_description,e.location,e.application_url,
		e.resume_id,COALESCE(r.name,''),COALESCE(r.original_filename,''),e.match_score,e.email_subject,e.email_body,e.status,e.provider_error,e.sent_at,e.created_at
		FROM email_applications e LEFT JOIN resumes r ON r.id=e.resume_id ORDER BY e.created_at DESC LIMIT 500`)
	if err != nil {
		serverError(c, err)
		return
	}
	defer rows.Close()
	out := []emailApplication{}
	for rows.Next() {
		var item emailApplication
		var rid sql.NullInt64
		if err := rows.Scan(&item.ID, &item.CompanyName, &item.ContactEmail, &item.JobTitle, &item.JobDescription, &item.Location, &item.ApplicationURL,
			&rid, &item.ResumeName, &item.ResumeFileName, &item.MatchScore, &item.EmailSubject, &item.EmailBody, &item.Status, &item.ProviderError, &item.SentAt, &item.CreatedAt); err != nil {
			serverError(c, err)
			return
		}
		if rid.Valid {
			item.ResumeID = &rid.Int64
		}
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		serverError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": out, "mail_configured": h.MailAPIURL != "" && h.MailAPIKey != "" && h.MailFrom != ""})
}

func (h Handler) ImportEmailApplications(c *gin.Context) {
	if !h.requireDB(c) {
		return
	}
	var in struct {
		Jobs []emailApplicationInput `json:"jobs"`
	}
	if err := c.ShouldBindJSON(&in); err != nil || len(in.Jobs) == 0 || len(in.Jobs) > 500 {
		badRequest(c, "provide a JSON jobs array with 1 to 500 entries")
		return
	}
	ctx := c.Request.Context()
	resumes, err := h.DB.QueryContext(ctx, `SELECT id,name,original_filename,file_key,text_content FROM resumes WHERE text_content IS NOT NULL ORDER BY is_active DESC,updated_at DESC`)
	if err != nil {
		serverError(c, err)
		return
	}
	type resumeChoice struct {
		id                        int64
		name, filename, key, text string
	}
	choices := []resumeChoice{}
	for resumes.Next() {
		var r resumeChoice
		if err := resumes.Scan(&r.id, &r.name, &r.filename, &r.key, &r.text); err != nil {
			resumes.Close()
			serverError(c, err)
			return
		}
		choices = append(choices, r)
	}
	if err := resumes.Err(); err != nil {
		resumes.Close()
		serverError(c, err)
		return
	}
	resumes.Close()
	tx, err := h.DB.BeginTx(ctx, nil)
	if err != nil {
		serverError(c, err)
		return
	}
	defer tx.Rollback()
	created := []emailApplication{}
	for _, row := range in.Jobs {
		row.CompanyName = strings.TrimSpace(row.CompanyName)
		row.ContactEmail = strings.TrimSpace(row.ContactEmail)
		row.JobTitle = strings.TrimSpace(row.JobTitle)
		if row.CompanyName == "" || row.JobTitle == "" || strings.TrimSpace(row.JobDescription) == "" {
			badRequest(c, "each job needs company_name, job_title, and job_description")
			return
		}
		addr, err := mail.ParseAddress(row.ContactEmail)
		if err != nil || addr.Address != row.ContactEmail {
			badRequest(c, "each contact_email must be a valid email address")
			return
		}
		bestScore := -1
		var best *resumeChoice
		bestMatch := resume.Match{}
		for i := range choices {
			match := resume.MatchJob(choices[i].text, row.JobTitle+"\n"+row.JobDescription)
			if match.Score > bestScore {
				bestScore, best = match.Score, &choices[i]
				bestMatch = match
			}
		}
		if bestScore < 0 {
			bestScore = 0
		}
		subject := "Application: " + row.JobTitle + " — " + row.CompanyName
		body := fmt.Sprintf("Hello Hiring Team,\n\nI’m writing to apply for the %s role at %s. My experience appears to align with the position, and I’ve attached my resume for your review.\n\nI’d welcome the opportunity to discuss how I could contribute to your team.\n\nThank you for your time,\n[Your name]", row.JobTitle, row.CompanyName)
		if len(bestMatch.MatchedSkills) > 0 {
			skills := bestMatch.MatchedSkills
			if len(skills) > 4 {
				skills = skills[:4]
			}
			body = fmt.Sprintf("Hello Hiring Team,\n\nI’m writing to apply for the %s role at %s. My background includes %s, which aligns with the role’s requirements. I’ve attached my resume for your review.\n\nI’d welcome the opportunity to discuss how I could contribute to your team.\n\nThank you for your time,\n[Your name]", row.JobTitle, row.CompanyName, strings.Join(skills, ", "))
		}
		if best != nil && h.AI.Enabled() {
			if letter, err := h.AI.CoverLetter(ctx, best.text, row.JobTitle+"\n"+row.JobDescription); err == nil {
				body = "Hello Hiring Team,\n\nI’m applying for the " + row.JobTitle + " role at " + row.CompanyName + ".\n\n" + letter + "\n\nThank you for your time,\n[Your name]"
			}
		}
		var resumeID any
		if best != nil {
			resumeID = best.id
		}
		status := "needs_review"
		if best != nil && bestScore >= 60 {
			status = "draft"
		}
		var item emailApplication
		var rid sql.NullInt64
		err = tx.QueryRowContext(ctx, `INSERT INTO email_applications(company_name,contact_email,job_title,job_description,location,application_url,resume_id,match_score,email_subject,email_body,status)
			VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11) RETURNING id,company_name,contact_email,job_title,job_description,location,application_url,resume_id,match_score,email_subject,email_body,status,created_at`,
			row.CompanyName, row.ContactEmail, row.JobTitle, row.JobDescription, row.Location, row.ApplicationURL, resumeID, bestScore, subject, body, status).
			Scan(&item.ID, &item.CompanyName, &item.ContactEmail, &item.JobTitle, &item.JobDescription, &item.Location, &item.ApplicationURL, &rid, &item.MatchScore, &item.EmailSubject, &item.EmailBody, &item.Status, &item.CreatedAt)
		if err != nil {
			serverError(c, err)
			return
		}
		if rid.Valid {
			item.ResumeID = &rid.Int64
			item.ResumeName = best.name
			item.ResumeFileName = best.filename
		}
		created = append(created, item)
	}
	if err := tx.Commit(); err != nil {
		serverError(c, err)
		return
	}
	c.JSON(http.StatusCreated, gin.H{"data": created, "imported": len(created)})
}

func (h Handler) UpdateEmailApplication(c *gin.Context) {
	if !h.requireDB(c) {
		return
	}
	id, ok := parseID(c)
	if !ok {
		return
	}
	var in struct {
		EmailSubject string `json:"email_subject"`
		EmailBody    string `json:"email_body"`
	}
	if err := c.ShouldBindJSON(&in); err != nil || strings.TrimSpace(in.EmailSubject) == "" || strings.TrimSpace(in.EmailBody) == "" {
		badRequest(c, "email_subject and email_body are required")
		return
	}
	result, err := h.DB.ExecContext(c.Request.Context(), `UPDATE email_applications SET email_subject=$2,email_body=$3,status=CASE WHEN status='needs_review' THEN 'draft' ELSE status END,updated_at=NOW() WHERE id=$1 AND status<>'sent'`, id, strings.TrimSpace(in.EmailSubject), strings.TrimSpace(in.EmailBody))
	if err != nil {
		serverError(c, err)
		return
	}
	n, _ := result.RowsAffected()
	if n == 0 {
		notFound(c, "editable email draft")
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

type mailAttachment struct {
	Filename      string `json:"filename"`
	ContentType   string `json:"content_type"`
	ContentBase64 string `json:"content_base64"`
}
type mailRequest struct {
	From        string           `json:"from"`
	To          string           `json:"to"`
	Subject     string           `json:"subject"`
	Text        string           `json:"text"`
	Attachments []mailAttachment `json:"attachments"`
}

func (h Handler) SendEmailApplication(c *gin.Context) {
	if !h.requireDB(c) {
		return
	}
	id, ok := parseID(c)
	if !ok {
		return
	}
	if h.MailAPIURL == "" || h.MailAPIKey == "" || h.MailFrom == "" {
		c.JSON(http.StatusNotImplemented, gin.H{"error": "mail provider is not configured; set MAIL_API_URL, MAIL_API_KEY, and MAIL_FROM", "code": "mail_not_configured"})
		return
	}
	ctx := c.Request.Context()
	tx, err := h.DB.BeginTx(ctx, nil)
	if err != nil {
		serverError(c, err)
		return
	}
	defer tx.Rollback()
	var to, subject, body, fileKey, filename, contentType string
	var score int
	var resumeID sql.NullInt64
	err = tx.QueryRowContext(ctx, `SELECT e.contact_email,e.email_subject,e.email_body,e.match_score,e.resume_id,COALESCE(r.file_key,''),COALESCE(r.original_filename,''),COALESCE(r.content_type,'') FROM email_applications e LEFT JOIN resumes r ON r.id=e.resume_id WHERE e.id=$1 AND e.status IN ('draft','failed') FOR UPDATE OF e`, id).Scan(&to, &subject, &body, &score, &resumeID, &fileKey, &filename, &contentType)
	if err == sql.ErrNoRows {
		notFound(c, "sendable email draft")
		return
	}
	if err != nil {
		serverError(c, err)
		return
	}
	if !resumeID.Valid || fileKey == "" {
		badRequest(c, "a matched resume file is required before sending")
		return
	}
	if score < 60 {
		badRequest(c, "resume match is below 60%; review this draft and choose a suitable resume before sending")
		return
	}
	if _, err = tx.ExecContext(ctx, `UPDATE email_applications SET status='sending',provider_error='',updated_at=NOW() WHERE id=$1`, id); err != nil {
		serverError(c, err)
		return
	}
	if err = tx.Commit(); err != nil {
		serverError(c, err)
		return
	}
	path, err := h.Store.Path(fileKey)
	if err == nil {
		var data []byte
		data, err = os.ReadFile(path)
		if err == nil {
			var payload mailRequest
			payload = mailRequest{From: h.MailFrom, To: to, Subject: subject, Text: body, Attachments: []mailAttachment{{Filename: filename, ContentType: contentType, ContentBase64: base64.StdEncoding.EncodeToString(data)}}}
			var raw []byte
			raw, err = json.Marshal(payload)
			if err == nil {
				req, e := http.NewRequestWithContext(ctx, http.MethodPost, h.MailAPIURL, bytes.NewReader(raw))
				err = e
				if err == nil {
					req.Header.Set("Content-Type", "application/json")
					if h.MailAPIKey != "" {
						req.Header.Set("Authorization", "Bearer "+h.MailAPIKey)
					}
					client := &http.Client{Timeout: 30 * time.Second}
					var resp *http.Response
					resp, err = client.Do(req)
					if err == nil {
						defer resp.Body.Close()
						response, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
						if resp.StatusCode < 200 || resp.StatusCode >= 300 {
							err = fmt.Errorf("mail provider returned %d: %s", resp.StatusCode, strings.TrimSpace(string(response)))
						}
					}
				}
			}
		}
	}
	if err != nil {
		_, _ = h.DB.ExecContext(context.Background(), `UPDATE email_applications SET status='failed',provider_error=$2,updated_at=NOW() WHERE id=$1`, id, err.Error())
		c.JSON(http.StatusBadGateway, gin.H{"error": "mail provider send failed", "detail": err.Error()})
		return
	}
	_, _ = h.DB.ExecContext(ctx, `UPDATE email_applications SET status='sent',sent_at=NOW(),updated_at=NOW() WHERE id=$1`, id)
	c.JSON(http.StatusOK, gin.H{"ok": true, "status": "sent"})
}

// ParseCompanyContactCSV converts a simple UTF-8 CSV upload to the canonical JSON row shape.
func parseCompanyContactCSV(data []byte) ([]emailApplicationInput, error) {
	r := csv.NewReader(strings.NewReader(string(data)))
	r.FieldsPerRecord = -1
	records, err := r.ReadAll()
	if err != nil {
		return nil, err
	}
	if len(records) < 2 {
		return nil, fmt.Errorf("CSV must have a header and at least one job")
	}
	indexes := map[string]int{}
	for i, h := range records[0] {
		indexes[strings.ToLower(strings.TrimSpace(strings.TrimPrefix(h, "\ufeff")))] = i
	}
	get := func(row []string, key string) string {
		i, ok := indexes[key]
		if !ok || i >= len(row) {
			return ""
		}
		return strings.TrimSpace(row[i])
	}
	rows := []emailApplicationInput{}
	for _, r := range records[1:] {
		if len(strings.TrimSpace(strings.Join(r, ""))) == 0 {
			continue
		}
		rows = append(rows, emailApplicationInput{CompanyName: get(r, "company_name"), ContactEmail: get(r, "contact_email"), JobTitle: get(r, "job_title"), JobDescription: get(r, "job_description"), Location: get(r, "location"), ApplicationURL: get(r, "application_url")})
	}
	return rows, nil
}
