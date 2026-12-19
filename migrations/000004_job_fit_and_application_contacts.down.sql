DROP INDEX IF EXISTS idx_jobs_contact_email;
ALTER TABLE applications
    DROP COLUMN IF EXISTS email_sent_at,
    DROP COLUMN IF EXISTS job_description,
    DROP COLUMN IF EXISTS company_address,
    DROP COLUMN IF EXISTS contact_phone,
    DROP COLUMN IF EXISTS contact_email;
ALTER TABLE jobs
    DROP COLUMN IF EXISTS contact_phone,
    DROP COLUMN IF EXISTS contact_email;
