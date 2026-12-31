package handlers

import (
	"context"
	"database/sql"
	"encoding/csv"
	"fmt"
	"net/http"
	"net/mail"
	"os"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"jarvis/backend/internal/mailer"
	"jarvis/backend/internal/resume"
)

type emailApplicationInput struct {
	CompanyName    string `json:"company_name"`
	ContactEmail   string `json:"contact_email"`
	JobTitle       string `json:"job_title"`
	JobDescription string `json:"job_description"`
	Location       string `json:"location"`
	ApplicationURL string `json:"application_url"`
	EmailType      string `json:"email_type"`
}

type emailApplication struct {
	ID             int64      `json:"id"`
	CompanyName    string     `json:"company_name"`
	ContactEmail   string     `json:"contact_email"`
	JobTitle       string     `json:"job_title"`
	JobDescription string     `json:"job_description"`
	Location       string     `json:"location"`
	ApplicationURL string     `json:"application_url"`
	EmailType      string     `json:"email_type"`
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
	rows, err := h.DB.QueryContext(c.Request.Context(), `SELECT e.id,e.company_name,e.contact_email,e.job_title,e.job_description,e.location,e.application_url,e.email_type,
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
		if err := rows.Scan(&item.ID, &item.CompanyName, &item.ContactEmail, &item.JobTitle, &item.JobDescription, &item.Location, &item.ApplicationURL, &item.EmailType,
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
	provider := ""
	configured := h.Mailer != nil && h.Mailer.Configured()
	if h.Mailer != nil {
		provider = h.Mailer.Name()
	}
	c.JSON(http.StatusOK, gin.H{"data": out, "mail_configured": configured, "sender_configured": configured, "sender_provider": provider})
}

func (h Handler) ImportEmailApplications(c *gin.Context) {
	if !h.requireDB(c) {
		return
	}
	var in struct {
		Jobs      []emailApplicationInput `json:"jobs"`
		ResumeID  int64                   `json:"resume_id"`
		EmailType string                  `json:"email_type"`
	}
	if err := c.ShouldBindJSON(&in); err != nil || len(in.Jobs) == 0 || len(in.Jobs) > 500 {
		badRequest(c, "provide a JSON jobs array with 1 to 500 entries")
		return
	}
	defaultType := normalizeEmailType(in.EmailType)
	if defaultType == "" {
		defaultType = "application"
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
		if row.JobTitle == "" {
			badRequest(c, "each contact needs a job_title or designation")
			return
		}
		addr, err := mail.ParseAddress(row.ContactEmail)
		if err != nil || addr.Address != row.ContactEmail {
			badRequest(c, "each contact_email must be a valid email address")
			return
		}
		bestScore := -1
		var best *resumeChoice
		for i := range choices {
			match := resume.MatchJob(choices[i].text, row.JobTitle+"\n"+row.JobDescription)
			if match.Score > bestScore {
				bestScore, best = match.Score, &choices[i]
			}
		}
		if bestScore < 0 {
			bestScore = 0
		}
		if in.ResumeID > 0 {
			best = nil
			for i := range choices {
				if choices[i].id == in.ResumeID {
					best = &choices[i]
					break
				}
			}
			if best == nil {
				badRequest(c, "selected resume was not found")
				return
			}
			bestScore = 0
			if strings.TrimSpace(row.JobDescription) != "" {
				bestScore = resume.MatchJob(best.text, row.JobTitle+"\n"+row.JobDescription).Score
			}
		}
		rowType := normalizeEmailType(row.EmailType)
		if rowType == "" {
			rowType = defaultType
		}
		subject, body := defaultEmailDraft(rowType, row.JobTitle)
		var resumeID any
		if best != nil {
			resumeID = best.id
		}
		status := "draft"
		if best == nil {
			status = "needs_review"
		}
		var item emailApplication
		var rid sql.NullInt64
		err = tx.QueryRowContext(ctx, `INSERT INTO email_applications(company_name,contact_email,job_title,job_description,location,application_url,resume_id,match_score,email_type,email_subject,email_body,status)
			VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12) RETURNING id,company_name,contact_email,job_title,job_description,location,application_url,email_type,resume_id,match_score,email_subject,email_body,status,created_at`,
			row.CompanyName, row.ContactEmail, row.JobTitle, row.JobDescription, row.Location, row.ApplicationURL, resumeID, bestScore, rowType, subject, body, status).
			Scan(&item.ID, &item.CompanyName, &item.ContactEmail, &item.JobTitle, &item.JobDescription, &item.Location, &item.ApplicationURL, &item.EmailType, &rid, &item.MatchScore, &item.EmailSubject, &item.EmailBody, &item.Status, &item.CreatedAt)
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
		EmailType    string `json:"email_type"`
		ResumeID     int64  `json:"resume_id"`
	}
	if err := c.ShouldBindJSON(&in); err != nil {
		badRequest(c, "invalid JSON body")
		return
	}
	in.EmailType = normalizeEmailType(in.EmailType)
	if strings.TrimSpace(in.EmailSubject) == "" || strings.TrimSpace(in.EmailBody) == "" || in.EmailType == "" {
		badRequest(c, "email_type, email_subject, and email_body are required")
		return
	}
	var title, description string
	if err := h.DB.QueryRowContext(c.Request.Context(), `SELECT job_title,job_description FROM email_applications WHERE id=$1 AND status<>'sent'`, id).Scan(&title, &description); err != nil {
		if err == sql.ErrNoRows {
			notFound(c, "editable email draft")
		} else {
			serverError(c, err)
		}
		return
	}
	var resumeValue any
	score := 0
	if in.ResumeID > 0 {
		var text string
		if err := h.DB.QueryRowContext(c.Request.Context(), `SELECT text_content FROM resumes WHERE id=$1 AND text_content IS NOT NULL`, in.ResumeID).Scan(&text); err != nil {
			if err == sql.ErrNoRows {
				badRequest(c, "selected resume was not found")
			} else {
				serverError(c, err)
			}
			return
		}
		resumeValue = in.ResumeID
		if strings.TrimSpace(description) != "" {
			score = resume.MatchJob(text, title+"\n"+description).Score
		}
	}
	result, err := h.DB.ExecContext(c.Request.Context(), `UPDATE email_applications SET email_type=$2,email_subject=$3,email_body=$4,resume_id=$5,match_score=$6,status=CASE WHEN status='needs_review' THEN 'draft' ELSE status END,updated_at=NOW() WHERE id=$1 AND status<>'sent'`, id, in.EmailType, strings.TrimSpace(in.EmailSubject), strings.TrimSpace(in.EmailBody), resumeValue, score)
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

func (h Handler) SendEmailApplication(c *gin.Context) {
	if !h.requireDB(c) {
		return
	}
	id, ok := parseID(c)
	if !ok {
		return
	}
	if h.Mailer == nil || !h.Mailer.Configured() {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "no mail provider is configured", "code": "sender_not_configured"})
		return
	}
	if err := h.sendEmailApplication(c.Request.Context(), id); err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": "email was not sent", "detail": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "status": "sent"})
}

type batchSendResult struct {
	ID     int64  `json:"id"`
	Status string `json:"status"`
	Error  string `json:"error,omitempty"`
}

func (h Handler) SendEmailApplicationsBatch(c *gin.Context) {
	if !h.requireDB(c) {
		return
	}
	if h.Mailer == nil || !h.Mailer.Configured() {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "no mail provider is configured", "code": "sender_not_configured"})
		return
	}
	var in struct {
		IDs []int64 `json:"ids"`
	}
	if err := c.ShouldBindJSON(&in); err != nil || len(in.IDs) == 0 || len(in.IDs) > 20 {
		badRequest(c, "provide between 1 and 20 draft IDs")
		return
	}
	seen := map[int64]bool{}
	results := make([]batchSendResult, 0, len(in.IDs))
	for _, id := range in.IDs {
		if id <= 0 || seen[id] {
			continue
		}
		seen[id] = true
		result := batchSendResult{ID: id}
		if err := h.sendEmailApplication(c.Request.Context(), id); err != nil {
			result.Status, result.Error = "failed", err.Error()
		} else {
			result.Status = "sent"
		}
		results = append(results, result)
	}
	c.JSON(http.StatusOK, gin.H{"data": results, "sent": countBatch(results, "sent"), "failed": countBatch(results, "failed")})
}

func countBatch(results []batchSendResult, status string) int {
	count := 0
	for _, result := range results {
		if result.Status == status {
			count++
		}
	}
	return count
}

func (h Handler) sendEmailApplication(ctx context.Context, id int64) error {
	tx, err := h.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var message mailer.Message
	var fileKey string
	err = tx.QueryRowContext(ctx, `SELECT e.contact_email,e.email_subject,e.email_body,COALESCE(r.file_key,''),COALESCE(r.original_filename,''),COALESCE(r.content_type,'')
		FROM email_applications e LEFT JOIN resumes r ON r.id=e.resume_id WHERE e.id=$1 AND e.status IN ('draft','failed') FOR UPDATE OF e`, id).
		Scan(&message.To, &message.Subject, &message.Body, &fileKey, &message.FileName, &message.ContentType)
	if err == sql.ErrNoRows {
		return fmt.Errorf("draft is not sendable; it may already be sent or currently sending")
	}
	if err != nil {
		return err
	}
	if fileKey == "" {
		return fmt.Errorf("choose a resume with an uploaded file before sending")
	}
	if _, err := tx.ExecContext(ctx, `UPDATE email_applications SET status='sending',provider_error='',updated_at=NOW() WHERE id=$1`, id); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if h.Store == nil {
		err = fmt.Errorf("resume file storage is unavailable")
	} else {
		path, pathErr := h.Store.Path(fileKey)
		if pathErr != nil {
			err = pathErr
		} else {
			message.Attachment, err = os.ReadFile(path)
		}
	}
	message.From = ""
	if err == nil {
		err = h.Mailer.Send(ctx, message)
	}
	if err != nil {
		_, _ = h.DB.ExecContext(context.Background(), `UPDATE email_applications SET status='failed',provider_error=$2,updated_at=NOW() WHERE id=$1`, id, err.Error())
		return err
	}
	_, err = h.DB.ExecContext(context.Background(), `UPDATE email_applications SET status='sent',provider_error='',sent_at=NOW(),updated_at=NOW() WHERE id=$1`, id)
	return err
}

func normalizeEmailType(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "application":
		return "application"
	case "introduction", "intro":
		return "introduction"
	case "follow_up", "follow-up", "followup":
		return "follow_up"
	default:
		return ""
	}
}

func defaultEmailDraft(kind, title string) (string, string) {
	title = strings.TrimSpace(title)
	if title == "" {
		title = "an opportunity"
	}
	switch normalizeEmailType(kind) {
	case "introduction":
		return "Interest in " + title + " opportunities", "Hello,\n\nI'm exploring " + title + " opportunities and wanted to introduce myself. My experience may be a good fit for your current or upcoming openings. I've attached my resume for your consideration.\n\nIf there's a suitable opportunity, I'd welcome the chance to speak.\n\nRegards,\n[Your name]"
	case "follow_up":
		return "Following up on my " + title + " application", "Hello,\n\nI'm following up on my application for a " + title + " position. I remain interested and would be happy to share any additional information that may be useful.\n\nThank you for your time.\n\nRegards,\n[Your name]"
	default:
		return "Application for " + title, "Hello,\n\nI'm reaching out to apply for the " + title + " position. My background and experience align with this kind of role, and I've attached my resume for your review.\n\nI'd be glad to share more about how I can contribute. Thank you for your time.\n\nRegards,\n[Your name]"
	}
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
