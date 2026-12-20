CREATE TABLE email_applications (
    id BIGSERIAL PRIMARY KEY,
    company_name TEXT NOT NULL,
    contact_email TEXT NOT NULL,
    job_title TEXT NOT NULL,
    job_description TEXT NOT NULL DEFAULT '',
    location TEXT NOT NULL DEFAULT '',
    application_url TEXT NOT NULL DEFAULT '',
    resume_id BIGINT REFERENCES resumes(id) ON DELETE SET NULL,
    match_score INT NOT NULL DEFAULT 0,
    email_subject TEXT NOT NULL,
    email_body TEXT NOT NULL,
    status TEXT NOT NULL DEFAULT 'draft' CHECK (status IN ('draft', 'needs_review', 'sending', 'sent', 'failed')),
    provider_error TEXT NOT NULL DEFAULT '',
    sent_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX idx_email_applications_status ON email_applications(status, created_at DESC);
