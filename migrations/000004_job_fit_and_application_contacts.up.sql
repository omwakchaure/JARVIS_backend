ALTER TABLE jobs
    ADD COLUMN contact_email TEXT NOT NULL DEFAULT '',
    ADD COLUMN contact_phone TEXT NOT NULL DEFAULT '';

UPDATE jobs
SET contact_email = COALESCE(substring(description FROM '([A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,})'), ''),
    contact_phone = COALESCE(substring(description FROM '(\+?[0-9][0-9 ()-]{7,}[0-9])'), '');

ALTER TABLE applications
    ADD COLUMN contact_email TEXT NOT NULL DEFAULT '',
    ADD COLUMN contact_phone TEXT NOT NULL DEFAULT '',
    ADD COLUMN company_address TEXT NOT NULL DEFAULT '',
    ADD COLUMN job_description TEXT NOT NULL DEFAULT '',
    ADD COLUMN email_sent_at TIMESTAMPTZ;

CREATE INDEX idx_jobs_contact_email ON jobs(contact_email) WHERE contact_email <> '';
