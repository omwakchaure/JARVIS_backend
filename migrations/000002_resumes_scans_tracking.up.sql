-- Resume storage + analysis
ALTER TABLE resumes DROP CONSTRAINT IF EXISTS resumes_resume_type_check;
ALTER TABLE resumes ADD CONSTRAINT resumes_resume_type_check
    CHECK (resume_type IN ('frontend','backend','full_stack','general','data','devops','mobile'));
ALTER TABLE resumes
    ADD COLUMN original_filename TEXT NOT NULL DEFAULT '',
    ADD COLUMN content_type TEXT NOT NULL DEFAULT '',
    ADD COLUMN size_bytes BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN text_content TEXT NOT NULL DEFAULT '',
    ADD COLUMN analysis JSONB,
    ADD COLUMN score INTEGER NOT NULL DEFAULT 0,
    ADD COLUMN ai_review TEXT NOT NULL DEFAULT '',
    ADD COLUMN updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW();

-- Job-board scanning
ALTER TABLE companies ADD COLUMN last_scanned_at TIMESTAMPTZ;
ALTER TABLE scan_runs
    ADD COLUMN company_id BIGINT REFERENCES companies(id) ON DELETE SET NULL,
    ADD COLUMN details TEXT NOT NULL DEFAULT '';
CREATE INDEX idx_scan_runs_created_at ON scan_runs(created_at DESC);

-- Tracking
CREATE INDEX idx_jobs_status ON jobs(status);
CREATE INDEX idx_jobs_created_at ON jobs(created_at DESC);
CREATE INDEX idx_applications_job_id ON applications(job_id);
