package postgres

import (
	"context"
	"database/sql"
	"time"

	"github.com/fjaeckel/ninerlog-api/internal/repository"
)

type retentionRepository struct {
	db *sql.DB
}

// NewRetentionRepository creates a new retention repository.
func NewRetentionRepository(db *sql.DB) repository.RetentionRepository {
	return &retentionRepository{db: db}
}

// tokenEndedAt is when a revoked or expired token stopped being usable.
const tokenEndedAt = `LEAST(expires_at, COALESCE(revoked_at, rotated_at, expires_at))`

func (r *retentionRepository) DeleteSessionsEndedBefore(ctx context.Context, before time.Time) (int64, error) {
	const query = `
		WITH ended AS (
			SELECT session_id
			FROM refresh_tokens
			GROUP BY session_id
			HAVING NOT bool_or(` + liveSessionPredicate + `)
			   AND MAX(` + tokenEndedAt + `) < $1
		),
		deleted AS (
			DELETE FROM refresh_tokens t
			USING ended
			WHERE t.session_id = ended.session_id
			RETURNING t.session_id
		)
		SELECT COUNT(DISTINCT session_id) FROM deleted
	`
	var count int64
	err := r.db.QueryRowContext(ctx, query, before).Scan(&count)
	return count, err
}

func (r *retentionRepository) ClearTokenClientDetailsBefore(ctx context.Context, before time.Time) (int64, error) {
	const query = `
		UPDATE refresh_tokens
		SET ip_address = '', user_agent = ''
		WHERE NOT (` + liveSessionPredicate + `)
		  AND ` + tokenEndedAt + ` < $1
		  AND (ip_address <> '' OR user_agent <> '')
	`
	return r.exec(ctx, query, before)
}

func (r *retentionRepository) DeleteEmailEventsBefore(ctx context.Context, before time.Time) (int64, error) {
	return r.exec(ctx, `DELETE FROM email_delivery_events WHERE created_at < $1`, before)
}

func (r *retentionRepository) exec(ctx context.Context, query string, before time.Time) (int64, error) {
	result, err := r.db.ExecContext(ctx, query, before)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}
