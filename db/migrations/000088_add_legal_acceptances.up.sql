-- One row per user and accepted version of a legal document.
CREATE TABLE legal_acceptances (
    user_id     UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    document    TEXT NOT NULL CHECK (document IN ('terms', 'privacy')),
    version     VARCHAR(32) NOT NULL,
    accepted_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (user_id, document, version)
);
