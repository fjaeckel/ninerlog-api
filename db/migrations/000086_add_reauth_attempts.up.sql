-- Password confirmations inside a signed-in session, counted apart from logins.
ALTER TABLE users ADD COLUMN reauth_failed_attempts INT NOT NULL DEFAULT 0;
ALTER TABLE users ADD COLUMN reauth_locked_until TIMESTAMPTZ;
