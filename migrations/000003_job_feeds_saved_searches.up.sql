-- Keyword job feeds (Remotive, Himalayas, Adzuna, JSearch…) and saved searches
ALTER TABLE jobs
    ADD COLUMN via TEXT NOT NULL DEFAULT '',
    ADD COLUMN salary TEXT NOT NULL DEFAULT '',
    ADD COLUMN is_remote BOOLEAN NOT NULL DEFAULT FALSE;
CREATE INDEX idx_jobs_source_name ON jobs(source_name);
CREATE INDEX idx_jobs_title_company ON jobs(lower(title), lower(company_name));

CREATE TABLE job_searches (
    id BIGSERIAL PRIMARY KEY,
    name TEXT NOT NULL,
    keywords TEXT NOT NULL,
    location TEXT NOT NULL DEFAULT '',
    remote_only BOOLEAN NOT NULL DEFAULT FALSE,
    sources TEXT NOT NULL DEFAULT '',          -- comma-separated feed IDs; empty = every enabled feed
    auto_run BOOLEAN NOT NULL DEFAULT TRUE,    -- included in "Scan everything" and auto-scan
    last_run_at TIMESTAMPTZ,
    last_found INTEGER NOT NULL DEFAULT 0,
    last_new INTEGER NOT NULL DEFAULT 0,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

ALTER TABLE scan_runs ADD COLUMN search_id BIGINT REFERENCES job_searches(id) ON DELETE SET NULL;
ALTER TABLE scan_runs ADD COLUMN label TEXT NOT NULL DEFAULT '';
