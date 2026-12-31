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
	"mime"
	"mime/multipart"
	"net/http"
	"net/mail"
	"net/textproto"
	"net/url"
	"os"
	"path/filepath"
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
	c.JSON(http.StatusOK, gin.H{"data": out, "mail_configured": gmailConfigured(h)})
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

func (h Handler) SendEmailApplication(c *gin.Context) {
	if !h.requireDB(c) {
		return
	}
	id, ok := parseID(c)
	if !ok {
		return
	}
	if !gmailConfigured(h) {
		c.JSON(http.StatusNotImplemented, gin.H{"error": "Gmail is not configured; set GMAIL_CLIENT_ID, GMAIL_CLIENT_SECRET, and GMAIL_REFRESH_TOKEN", "code": "gmail_not_configured"})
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
			err = h.sendGmailApplication(ctx, to, subject, body, filename, contentType, data)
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

func gmailConfigured(h Handler) bool {
	return strings.TrimSpace(h.GmailClientID) != "" && strings.TrimSpace(h.GmailClientSecret) != "" && strings.TrimSpace(h.GmailRefreshToken) != "" && strings.EqualFold(strings.TrimSpace(h.GmailUser), "omwakchaure1818@gmail.com")
}

func (h Handler) sendGmailApplication(ctx context.Context, to, subject, body, filename, contentType string, attachment []byte) error {
	form := url.Values{}
	form.Set("client_id", h.GmailClientID)
	form.Set("client_secret", h.GmailClientSecret)
	form.Set("refresh_token", h.GmailRefreshToken)
	form.Set("grant_type", "refresh_token")
	tokenReq, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://oauth2.googleapis.com/token", strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	tokenReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	client := &http.Client{Timeout: 30 * time.Second}
	tokenResp, err := client.Do(tokenReq)
	if err != nil {
		return fmt.Errorf("Gmail OAuth refresh failed: %w", err)
	}
	defer tokenResp.Body.Close()
	tokenData, _ := io.ReadAll(io.LimitReader(tokenResp.Body, 1<<20))
	if tokenResp.StatusCode < 200 || tokenResp.StatusCode >= 300 {
		return fmt.Errorf("Gmail OAuth refresh returned %d: %s", tokenResp.StatusCode, strings.TrimSpace(string(tokenData)))
	}
	var token struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.Unmarshal(tokenData, &token); err != nil || token.AccessToken == "" {
		return fmt.Errorf("Gmail OAuth response did not include an access token")
	}

	rawMessage, err := buildGmailMIME(h.GmailUser, to, subject, body, filename, contentType, attachment)
	if err != nil {
		return err
	}
	payload, err := json.Marshal(map[string]string{"raw": base64.RawURLEncoding.EncodeToString(rawMessage)})
	if err != nil {
		return err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://gmail.googleapis.com/gmail/v1/users/me/messages/send", bytes.NewReader(payload))
	if err != nil {
		return err
	}
	request.Header.Set("Authorization", "Bearer "+token.AccessToken)
	request.Header.Set("Content-Type", "application/json")
	response, err := client.Do(request)
	if err != nil {
		return fmt.Errorf("Gmail send request failed: %w", err)
	}
	defer response.Body.Close()
	responseData, _ := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return fmt.Errorf("Gmail API returned %d: %s", response.StatusCode, strings.TrimSpace(string(responseData)))
	}
	return nil
}

func buildGmailMIME(from, to, subject, body, filename, contentType string, attachment []byte) ([]byte, error) {
	var message bytes.Buffer
	fmt.Fprintf(&message, "From: %s\r\nTo: %s\r\nReply-To: %s\r\nSubject: %s\r\nMIME-Version: 1.0\r\n", from, to, from, mime.QEncoding.Encode("UTF-8", subject))
	writer := multipart.NewWriter(&message)
	fmt.Fprintf(&message, "Content-Type: multipart/mixed; boundary=%q\r\n\r\n", writer.Boundary())
	textHeader := textproto.MIMEHeader{}
	textHeader.Set("Content-Type", "text/plain; charset=UTF-8")
	textHeader.Set("Content-Transfer-Encoding", "8bit")
	part, err := writer.CreatePart(textHeader)
	if err != nil {
		return nil, err
	}
	if _, err := io.WriteString(part, body); err != nil {
		return nil, err
	}
	if filename = strings.ReplaceAll(strings.ReplaceAll(filepath.Base(filename), "\r", ""), "\n", ""); filename == "" || filename == "." {
		filename = "resume.pdf"
	}
	if _, _, err := mime.ParseMediaType(contentType); err != nil {
		contentType = "application/octet-stream"
	}
	attachmentHeader := textproto.MIMEHeader{}
	attachmentHeader.Set("Content-Type", contentType)
	attachmentHeader.Set("Content-Transfer-Encoding", "base64")
	attachmentHeader.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": filename}))
	part, err = writer.CreatePart(attachmentHeader)
	if err != nil {
		return nil, err
	}
	encoder := base64.NewEncoder(base64.StdEncoding, part)
	if _, err := encoder.Write(attachment); err != nil {
		return nil, err
	}
	if err := encoder.Close(); err != nil {
		return nil, err
	}
	if err := writer.Close(); err != nil {
		return nil, err
	}
	return message.Bytes(), nil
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
