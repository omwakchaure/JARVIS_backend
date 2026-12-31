ALTER TABLE email_applications
    ADD COLUMN email_type TEXT NOT NULL DEFAULT 'application'
    CHECK (email_type IN ('application', 'introduction', 'follow_up'));
