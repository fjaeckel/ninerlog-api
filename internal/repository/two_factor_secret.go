package repository

import (
	"context"

	"github.com/google/uuid"
)

// StoredTwoFactorSecret is one user's stored TOTP secret, as written.
type StoredTwoFactorSecret struct {
	UserID uuid.UUID
	Secret string
}

// TwoFactorSecretRepository finds and rewrites stored TOTP secrets by the
// prefix that marks their encoding.
type TwoFactorSecretRepository interface {
	// ListWithoutPrefix returns up to limit stored secrets that do not start
	// with prefix, for users whose id sorts after afterID, ordered by id.
	ListWithoutPrefix(ctx context.Context, prefix string, afterID uuid.UUID, limit int) ([]StoredTwoFactorSecret, error)

	// CountWithoutPrefix counts stored secrets that do not start with prefix.
	CountWithoutPrefix(ctx context.Context, prefix string) (int, error)

	// CountWithPrefix counts stored secrets that start with prefix.
	CountWithPrefix(ctx context.Context, prefix string) (int, error)

	// Replace sets a user's secret to next only while it still equals current,
	// and reports whether it did.
	Replace(ctx context.Context, userID uuid.UUID, current, next string) (bool, error)
}
