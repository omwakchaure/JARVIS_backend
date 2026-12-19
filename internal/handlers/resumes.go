package handlers

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"jarvis/backend/internal/ai"
	"jarvis/backend/internal/jobfit"
	"jarvis/backend/internal/resume"
)

var resumeTypes = map[string]bool{"frontend": true, "backend": true, "full_stack": true, "general": true, "data": true, "devops": true, "mobile": true}

type Resume struct {
	ID               int64           `json:"id"`
	Name             string          `json:"name"`
	ResumeType       string          `json:"resume_type"`
	OriginalFilename string          `json:"original_filename"`
	ContentType      string          `json:"content_type"`
	SizeBytes        int64           `json:"size_bytes"`
	Score            int             `json:"score"`
	Rating           string          `json:"rating"`
	SkillCount       int             `json:"skill_count"`
	IsActive         bool            `json:"is_active"`
	HasFile          bool            `json:"has_file"`
	TextContent      *string         `json:"text_content,omitempty"`
	Analysis         json.RawMessage `json:"analysis,omitempty"`
	AIReview         *string         `json:"ai_review,omitempty"`
	CreatedAt        string          `json:"created_at"`
	UpdatedAt        string          `json:"updated_at"`
}

const resumeColumns = `id, name, resume_type, original_filename, content_type, size_bytes, score,
	COALESCE(analysis->>'rating', ''), COALESCE((analysis->>'skill_count')::int, 0), is_active, file_key <> '',
	created_at, updated_at`

func scanResume(row interface{ Scan(...any) error }, extra ...any) (Resume, error) {
	var r Resume
	var created, updated time.Time
	dest := append([]any{&r.ID, &r.Name, &r.ResumeType, &r.OriginalFilename, &r.ContentType, &r.SizeBytes, &r.Score,
		&r.Rating, &r.SkillCount, &r.IsActive, &r.HasFile, &created, &updated}, extra...)
	err := row.Scan(dest...)
	r.CreatedAt, r.UpdatedAt = fmtTime(created), fmtTime(updated)
	return r, err
}

func (h Handler) ListResumes(c *gin.Context) {
	if !h.requireDB(c) {
		return
	}
	rows, err := h.DB.QueryContext(c.Request.Context(), `SELECT `+resumeColumns+` FROM resumes ORDER BY is_active DESC, updated_at DESC`)
	if err != nil {
		serverError(c, err)
		return
	}
	defer rows.Close()
	data := []Resume{}
	for rows.Next() {
		r, err := scanResume(rows)
		if err != nil {
			serverError(c, err)
			return
		}
		data = append(data, r)
	}
	c.JSON(http.StatusOK, gin.H{"data": data})
}

func (h Handler) loadResume(c *gin.Context, id int64) (Resume, string, bool) {
	var text, review, fileKey string
	var analysis []byte
	r, err := scanResume(h.DB.QueryRowContext(c.Request.Context(),
		`SELECT `+resumeColumns+`, text_content, analysis, ai_review, file_key FROM resumes WHERE id = $1`, id),
		&text, &analysis, &review, &fileKey)
	if errors.Is(err, sql.ErrNoRows) {
		notFound(c, "resume")
		return r, "", false
	}
	if err != nil {
		serverError(c, err)
		return r, "", false
	}
	r.TextContent, r.AIReview = &text, &review
	if len(analysis) > 0 {
		r.Analysis = analysis
	}
	return r, fileKey, true
}

func (h Handler) GetResume(c *gin.Context) {
	if !h.requireDB(c) {
		return
	}
	id, ok := parseID(c)
	if !ok {
		return
	}
	if r, _, ok := h.loadResume(c, id); ok {
		c.JSON(http.StatusOK, gin.H{"data": r})
	}
}

// readUpload reads the "file" form field, enforcing size and type limits.
func (h Handler) readUpload(c *gin.Context) (*multipart.FileHeader, []byte, string, bool) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, h.MaxUploadSize+1<<20)
	header, err := c.FormFile("file")
	if err != nil {
		if strings.Contains(err.Error(), "too large") {
			c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": fmt.Sprintf("file is larger than %d MB", h.MaxUploadSize>>20)})
		} else {
			badRequest(c, "attach a resume file in the \"file\" field")
		}
		return nil, nil, "", false
	}
	if header.Size > h.MaxUploadSize {
		c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": fmt.Sprintf("file is larger than %d MB", h.MaxUploadSize>>20)})
		return nil, nil, "", false
	}
	ext, ok := resume.SupportedExt(header.Filename)
	if !ok {
		c.JSON(http.StatusUnsupportedMediaType, gin.H{"error": resume.ErrUnsupportedType.Error()})
		return nil, nil, "", false
	}
	f, err := header.Open()
	if err != nil {
		badRequest(c, "could not read upload")
		return nil, nil, "", false
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, h.MaxUploadSize+1))
	if err != nil {
		badRequest(c, "could not read upload")
		return nil, nil, "", false
	}
	return header, data, ext, true
}

func (h Handler) UploadResume(c *gin.Context) {
	if !h.requireDB(c) {
		return
	}
	var resumeCount int
	if err := h.DB.QueryRowContext(c.Request.Context(), `SELECT COUNT(*) FROM resumes`).Scan(&resumeCount); err != nil {
		serverError(c, err)
		return
	}
	if resumeCount >= 3 {
		c.JSON(http.StatusConflict, gin.H{"error": "you can keep up to three resume versions; delete one before uploading another"})
		return
	}
	header, data, ext, ok := h.readUpload(c)
	if !ok {
		return
	}
	text, err := resume.ExtractText(header.Filename, data)
	if err != nil {
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": err.Error()})
		return
	}
	analysis := resume.Analyze(text)
	analysisJSON, _ := json.Marshal(analysis)

	name := strings.TrimSpace(c.PostForm("name"))
	if name == "" {
		name = strings.TrimSuffix(filepath.Base(header.Filename), filepath.Ext(header.Filename))
	}
	if len(name) > 120 {
		name = name[:120]
	}
	resumeType := c.PostForm("resume_type")
	if resumeType == "" || resumeType == "auto" {
		resumeType = analysis.SuggestedType
	}
	if !resumeTypes[resumeType] {
		badRequest(c, "invalid resume_type")
		return
	}

	key, err := h.Store.Save(ext, data)
	if err != nil {
		serverError(c, err)
		return
	}
	var id int64
	err = h.DB.QueryRowContext(c.Request.Context(), `
		INSERT INTO resumes (name, resume_type, file_key, original_filename, content_type, size_bytes, text_content, analysis, score)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9) RETURNING id`,
		name, resumeType, key, filepath.Base(header.Filename), resume.ContentType(ext), len(data), text, analysisJSON, analysis.Score).Scan(&id)
	if err != nil {
		_ = h.Store.Delete(key)
		serverError(c, err)
		return
	}
	if r, _, ok := h.loadResume(c, id); ok {
		c.JSON(http.StatusCreated, gin.H{"data": r})
	}
}

func (h Handler) UpdateResume(c *gin.Context) {
	if !h.requireDB(c) {
		return
	}
	id, ok := parseID(c)
	if !ok {
		return
	}
	var in struct {
		Name        *string `json:"name"`
		ResumeType  *string `json:"resume_type"`
		IsActive    *bool   `json:"is_active"`
		TextContent *string `json:"text_content"`
	}
	if err := c.ShouldBindJSON(&in); err != nil {
		badRequest(c, "invalid JSON body")
		return
	}
	if in.ResumeType != nil && !resumeTypes[*in.ResumeType] {
		badRequest(c, "invalid resume_type")
		return
	}
	if in.Name != nil {
		trimmed := strings.TrimSpace(*in.Name)
		if trimmed == "" {
			badRequest(c, "name cannot be empty")
			return
		}
		in.Name = &trimmed
	}
	// Editing the text re-runs the analysis.
	var analysisJSON []byte
	var score *int
	if in.TextContent != nil {
		text := resume.Normalize(*in.TextContent)
		if text == "" {
			badRequest(c, "text_content cannot be empty")
			return
		}
		in.TextContent = &text
		a := resume.Analyze(text)
		analysisJSON, _ = json.Marshal(a)
		score = &a.Score
	}
	res, err := h.DB.ExecContext(c.Request.Context(), `
		UPDATE resumes SET
			name = COALESCE($2, name), resume_type = COALESCE($3, resume_type), is_active = COALESCE($4, is_active),
			text_content = COALESCE($5, text_content), analysis = COALESCE($6::jsonb, analysis), score = COALESCE($7, score),
			updated_at = NOW()
		WHERE id = $1`, id, in.Name, in.ResumeType, in.IsActive, in.TextContent, nullBytes(analysisJSON), score)
	if err != nil {
		serverError(c, err)
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		notFound(c, "resume")
		return
	}
	if r, _, ok := h.loadResume(c, id); ok {
		c.JSON(http.StatusOK, gin.H{"data": r})
	}
}

func nullBytes(b []byte) any {
	if b == nil {
		return nil
	}
	return string(b)
}

func (h Handler) ReanalyzeResume(c *gin.Context) {
	if !h.requireDB(c) {
		return
	}
	id, ok := parseID(c)
	if !ok {
		return
	}
	r, _, ok := h.loadResume(c, id)
	if !ok {
		return
	}
	a := resume.Analyze(*r.TextContent)
	analysisJSON, _ := json.Marshal(a)
	if _, err := h.DB.ExecContext(c.Request.Context(),
		`UPDATE resumes SET analysis = $2, score = $3, updated_at = NOW() WHERE id = $1`, id, analysisJSON, a.Score); err != nil {
		serverError(c, err)
		return
	}
	if r, _, ok := h.loadResume(c, id); ok {
		c.JSON(http.StatusOK, gin.H{"data": r})
	}
}

func (h Handler) DeleteResume(c *gin.Context) {
	if !h.requireDB(c) {
		return
	}
	id, ok := parseID(c)
	if !ok {
		return
	}
	var key string
	err := h.DB.QueryRowContext(c.Request.Context(), `DELETE FROM resumes WHERE id = $1 RETURNING file_key`, id).Scan(&key)
	if errors.Is(err, sql.ErrNoRows) {
		notFound(c, "resume")
		return
	}
	if err != nil {
		serverError(c, err)
		return
	}
	if key != "" {
		_ = h.Store.Delete(key)
	}
	c.Status(http.StatusNoContent)
}

// ResumeFile serves the original upload (inline, so PDFs preview in the browser).
func (h Handler) ResumeFile(c *gin.Context) {
	if !h.requireDB(c) {
		return
	}
	id, ok := parseID(c)
	if !ok {
		return
	}
	var key, filename, contentType string
	err := h.DB.QueryRowContext(c.Request.Context(), `SELECT file_key, original_filename, content_type FROM resumes WHERE id = $1`, id).
		Scan(&key, &filename, &contentType)
	if errors.Is(err, sql.ErrNoRows) {
		notFound(c, "resume")
		return
	}
	if err != nil {
		serverError(c, err)
		return
	}
	path, err := h.Store.Path(key)
	if err != nil {
		notFound(c, "resume file")
		return
	}
	disposition := "inline"
	if c.Query("download") == "1" {
		disposition = "attachment"
	}
	c.Header("Content-Type", contentType)
	c.Header("Content-Disposition", fmt.Sprintf(`%s; filename*=UTF-8''%s`, disposition, url.PathEscape(filename)))
	c.Header("X-Content-Type-Options", "nosniff")
	c.File(path)
}

// jobText resolves {job_id} or {description} into job text.
func (h Handler) jobText(c *gin.Context, jobID int64, description string) (string, *Job, bool) {
	if strings.TrimSpace(description) != "" {
		return description, nil, true
	}
	if jobID <= 0 {
		badRequest(c, "provide job_id or description")
		return "", nil, false
	}
	j, ok := h.loadJob(c, jobID)
	if !ok {
		return "", nil, false
	}
	return j.Title + "\n" + *j.Description, &j, true
}

type matchInput struct {
	JobID       int64  `json:"job_id"`
	Description string `json:"description"`
}

func (h Handler) MatchResume(c *gin.Context) {
	if !h.requireDB(c) {
		return
	}
	id, ok := parseID(c)
	if !ok {
		return
	}
	var in matchInput
	if err := c.ShouldBindJSON(&in); err != nil {
		badRequest(c, "invalid JSON body")
		return
	}
	r, _, ok := h.loadResume(c, id)
	if !ok {
		return
	}
	text, job, ok := h.jobText(c, in.JobID, in.Description)
	if !ok {
		return
	}
	m := resume.MatchJob(*r.TextContent, text)
	out := gin.H{"match": &m, "job": job}
	if job != nil { // stored jobs get the same verdict here as in the ranked list
		fit := jobfit.Evaluate(jobfit.NewProfile(*r.TextContent, r.ResumeType), fitJob(*job, text))
		m.Score, m.Verdict = fit.Score, fit.Verdict
		out["fit"] = fit
	}
	c.JSON(http.StatusOK, gin.H{"data": out})
}

type RankedJob struct {
	Job
	Score           int      `json:"score"`
	SkillMatchScore int      `json:"skill_match_score"`
	Verdict         string   `json:"verdict"`
	Reasons         []string `json:"reasons"`
	Concerns        []string `json:"concerns"`
	MatchedSkills   []string `json:"matched_skills"`
	MissingSkills   []string `json:"missing_skills"`
}

func fitJob(j Job, description string) jobfit.Job {
	fj := jobfit.Job{Title: j.Title, Description: description, Location: j.Location, Salary: j.Salary}
	if j.PostedAt != nil {
		if t, err := time.Parse(time.RFC3339, *j.PostedAt); err == nil {
			fj.PostedAt = &t
		}
	}
	return fj
}

// ResumeJobMatches ranks stored jobs by fit for this resume and says how many were hidden and why.
// Known mismatches (wrong role, too senior, not open to India, under 4 LPA, stale) are hidden; details a posting
// leaves out are reported as concerns. ?strict=1 also hides postings that don't state salary, experience and email.
func (h Handler) ResumeJobMatches(c *gin.Context) {
	if !h.requireDB(c) {
		return
	}
	id, ok := parseID(c)
	if !ok {
		return
	}
	r, _, ok := h.loadResume(c, id)
	if !ok {
		return
	}
	minScore := clampInt(c.Query("min_score"), jobfit.MinScore, 0, 100)
	strict := c.Query("strict") == "1"
	profile := jobfit.NewProfile(*r.TextContent, r.ResumeType)
	considered, hidden, seen := 0, map[string]int{}, map[string]bool{}
	rows, err := h.DB.QueryContext(c.Request.Context(), "SELECT "+jobColumns+`, j.description FROM jobs j
		WHERE j.status NOT IN ('ignored','archived') ORDER BY COALESCE(j.posted_at, j.created_at) DESC LIMIT 1000`)
	if err != nil {
		serverError(c, err)
		return
	}
	defer rows.Close()
	ranked := []RankedJob{}
	for rows.Next() {
		var desc string
		j, err := scanJob(rows, &desc)
		if err != nil {
			serverError(c, err)
			return
		}
		considered++
		fit := jobfit.Evaluate(profile, fitJob(j, desc))
		pay, payKnown := minimumINRAnnualSalary(j.Salary)
		if fit.Blocker == "" && payKnown && pay < minAnnualINR {
			fit.Blocker = "salary"
		}
		if fit.Blocker == "" && fit.Score < minScore {
			fit.Blocker = "weak"
		}
		skillScore := resume.MatchJob(*r.TextContent, j.Title+"\n"+desc).SkillScore
		if fit.Blocker == "" && strict && !meetsJobCriteria(j.Location, j.Salary, j.ContactEmail, j.Title+"\n"+desc, skillScore, 60) {
			fit.Blocker = "unconfirmed"
		}
		// Agencies repost one role under several company names; show it once.
		if body := truncate(desc, 300); fit.Blocker == "" && len(body) >= 200 {
			key := dedupKey(j.Title, "") + body
			if seen[key] {
				fit.Blocker = "duplicate"
			}
			seen[key] = true
		}
		if fit.Blocker != "" {
			hidden[fit.Blocker]++
			continue
		}
		if strings.TrimSpace(j.Salary) == "" {
			fit.Concerns = append(fit.Concerns, "Salary not stated")
		}
		ranked = append(ranked, RankedJob{Job: j, Score: fit.Score, SkillMatchScore: skillScore, Verdict: fit.Verdict,
			Reasons: fit.Reasons, Concerns: fit.Concerns, MatchedSkills: cap8(fit.Matched), MissingSkills: cap8(fit.Missing)})
	}
	if err := rows.Err(); err != nil {
		serverError(c, err)
		return
	}
	sort.SliceStable(ranked, func(i, k int) bool { return ranked[i].Score > ranked[k].Score })
	limit := clampInt(c.Query("limit"), 100, 1, 1000)
	if len(ranked) > limit {
		ranked = ranked[:limit]
	}
	c.JSON(http.StatusOK, gin.H{"data": ranked, "summary": gin.H{"considered": considered, "hidden": hidden, "years": profile.Years}})
}

func cap8(s []string) []string {
	if len(s) > 8 {
		return s[:8]
	}
	return s
}

func (h Handler) aiUnavailable(c *gin.Context, err error) {
	if errors.Is(err, ai.ErrNotConfigured) {
		c.JSON(http.StatusNotImplemented, gin.H{"error": err.Error(), "code": "ai_not_configured"})
		return
	}
	c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
}

// AIReviewResume asks the configured LLM for a coaching review (optionally for a job).
func (h Handler) AIReviewResume(c *gin.Context) {
	if !h.requireDB(c) {
		return
	}
	id, ok := parseID(c)
	if !ok {
		return
	}
	if !h.AI.Enabled() {
		h.aiUnavailable(c, ai.ErrNotConfigured)
		return
	}
	var in matchInput
	_ = c.ShouldBindJSON(&in)
	r, _, ok := h.loadResume(c, id)
	if !ok {
		return
	}
	jobText := ""
	if in.JobID > 0 || in.Description != "" {
		if jobText, _, ok = h.jobText(c, in.JobID, in.Description); !ok {
			return
		}
	}
	review, err := h.AI.ReviewResume(c.Request.Context(), *r.TextContent, jobText)
	if err != nil {
		h.aiUnavailable(c, err)
		return
	}
	if jobText == "" {
		_, _ = h.DB.ExecContext(c.Request.Context(), `UPDATE resumes SET ai_review = $2 WHERE id = $1`, id, review)
	}
	c.JSON(http.StatusOK, gin.H{"data": gin.H{"review": review, "model": h.AI.Model}})
}

func (h Handler) CoverLetter(c *gin.Context) {
	if !h.requireDB(c) {
		return
	}
	id, ok := parseID(c)
	if !ok {
		return
	}
	if !h.AI.Enabled() {
		h.aiUnavailable(c, ai.ErrNotConfigured)
		return
	}
	var in matchInput
	if err := c.ShouldBindJSON(&in); err != nil {
		badRequest(c, "invalid JSON body")
		return
	}
	r, _, ok := h.loadResume(c, id)
	if !ok {
		return
	}
	jobText, _, ok := h.jobText(c, in.JobID, in.Description)
	if !ok {
		return
	}
	letter, err := h.AI.CoverLetter(c.Request.Context(), *r.TextContent, jobText)
	if err != nil {
		h.aiUnavailable(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": gin.H{"letter": letter, "model": h.AI.Model}})
}

// QuickAnalyze analyses an uploaded file or pasted text without storing anything.
// Works even when no database is configured.
func (h Handler) QuickAnalyze(c *gin.Context) {
	var text string
	if strings.HasPrefix(c.ContentType(), "multipart/") {
		if _, err := c.FormFile("file"); err == nil {
			header, data, _, ok := h.readUpload(c)
			if !ok {
				return
			}
			extracted, err := resume.ExtractText(header.Filename, data)
			if err != nil {
				c.JSON(http.StatusUnprocessableEntity, gin.H{"error": err.Error()})
				return
			}
			text = extracted
		} else {
			text = c.PostForm("text")
		}
	} else {
		var in struct {
			Text           string `json:"text"`
			JobDescription string `json:"job_description"`
		}
		if err := c.ShouldBindJSON(&in); err != nil {
			badRequest(c, "send JSON {text} or a multipart file")
			return
		}
		text = in.Text
		c.Set("job_description", in.JobDescription)
	}
	text = resume.Normalize(text)
	if len(text) < 30 {
		badRequest(c, "resume text is too short to analyse")
		return
	}
	jobDescription := c.PostForm("job_description")
	if v, ok := c.Get("job_description"); ok {
		jobDescription, _ = v.(string)
	}
	out := gin.H{"analysis": resume.Analyze(text), "text": text}
	if strings.TrimSpace(jobDescription) != "" {
		out["match"] = resume.MatchJob(text, jobDescription)
	}
	c.JSON(http.StatusOK, gin.H{"data": out})
}
