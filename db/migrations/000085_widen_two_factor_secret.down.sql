-- Fails while any encrypted secret (longer than 64 chars) is stored; decrypt or
-- reset those enrolments before rolling back rather than truncating them.
ALTER TABLE users ALTER COLUMN two_factor_secret TYPE VARCHAR(64);

COMMENT ON COLUMN users.two_factor_secret IS 'Base32-encoded TOTP secret (encrypted at rest recommended)';
