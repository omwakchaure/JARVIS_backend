DROP INDEX IF EXISTS idx_applications_job_id;
DROP INDEX IF EXISTS idx_jobs_created_at;
DROP INDEX IF EXISTS idx_jobs_status;
DROP INDEX IF EXISTS idx_scan_runs_created_at;
ALTER TABLE scan_runs DROP COLUMN IF EXISTS details, DROP COLUMN IF EXISTS company_id;
ALTER TABLE companies DROP COLUMN IF EXISTS last_scanned_at;
ALTER TABLE resumes
    DROP COLUMN IF EXISTS updated_at,
    DROP COLUMN IF EXISTS ai_review,
    DROP COLUMN IF EXISTS score,
    DROP COLUMN IF EXISTS analysis,
    DROP COLUMN IF EXISTS text_content,
    DROP COLUMN IF EXISTS size_bytes,
    DROP COLUMN IF EXISTS content_type,
    DROP COLUMN IF EXISTS original_filename;
DELETE FROM resumes WHERE resume_type NOT IN ('frontend','backend','full_stack');
ALTER TABLE resumes DROP CONSTRAINT IF EXISTS resumes_resume_type_check;
ALTER TABLE resumes ADD CONSTRAINT resumes_resume_type_check CHECK (resume_type IN ('frontend','backend','full_stack'));
