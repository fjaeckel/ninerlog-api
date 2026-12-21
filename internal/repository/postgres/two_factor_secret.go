package postgres

import (
	"context"
	"database/sql"

	"github.com/fjaeckel/ninerlog-api/internal/repository"
	"github.com/google/uuid"
)

// TwoFactorSecretRepository reads and rewrites users.two_factor_secret.
type TwoFactorSecretRepository struct {
	db *sql.DB
}

var _ repository.TwoFactorSecretRepository = (*TwoFactorSecretRepository)(nil)

// NewTwoFactorSecretRepository returns a TwoFactorSecretRepository on db.
func NewTwoFactorSecretRepository(db *sql.DB) *TwoFactorSecretRepository {
	return &TwoFactorSecretRepository{db: db}
}

// ListWithoutPrefix pages through secrets not starting with prefix by user id.
func (r *TwoFactorSecretRepository) ListWithoutPrefix(ctx context.Context, prefix string, afterID uuid.UUID, limit int) ([]repository.StoredTwoFactorSecret, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT id, two_factor_secret
		FROM users
		WHERE two_factor_secret IS NOT NULL
		  AND left(two_factor_secret, length($1)) <> $1
		  AND id > $2
		ORDER BY id
		LIMIT $3
	`, prefix, afterID, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []repository.StoredTwoFactorSecret
	for rows.Next() {
		var s repository.StoredTwoFactorSecret
		if err := rows.Scan(&s.UserID, &s.Secret); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// CountWithoutPrefix counts secrets not starting with prefix.
func (r *TwoFactorSecretRepository) CountWithoutPrefix(ctx context.Context, prefix string) (int, error) {
	var n int
	err := r.db.QueryRowContext(ctx, `
		SELECT COUNT(*)
		FROM users
		WHERE two_factor_secret IS NOT NULL
		  AND left(two_factor_secret, length($1)) <> $1
	`, prefix).Scan(&n)
	return n, err
}

// CountWithPrefix counts secrets starting with prefix.
func (r *TwoFactorSecretRepository) CountWithPrefix(ctx context.Context, prefix string) (int, error) {
	var n int
	err := r.db.QueryRowContext(ctx, `
		SELECT COUNT(*)
		FROM users
		WHERE left(two_factor_secret, length($1)) = $1
	`, prefix).Scan(&n)
	return n, err
}

// Replace is a conditional UPDATE on the current value.
func (r *TwoFactorSecretRepository) Replace(ctx context.Context, userID uuid.UUID, current, next string) (bool, error) {
	res, err := r.db.ExecContext(ctx, `
		UPDATE users
		SET two_factor_secret = $3, updated_at = NOW()
		WHERE id = $1 AND two_factor_secret = $2
	`, userID, current, next)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n == 1, nil
}
