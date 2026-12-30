package postgres

import (
	"context"
	"database/sql"

	"github.com/fjaeckel/ninerlog-api/internal/repository"
	"github.com/google/uuid"
	"github.com/lib/pq"
)

type legalAcceptanceRepository struct {
	db *sql.DB
}

// NewLegalAcceptanceRepository creates a new legal acceptance repository.
func NewLegalAcceptanceRepository(db *sql.DB) repository.LegalAcceptanceRepository {
	return &legalAcceptanceRepository{db: db}
}

// splitAcceptances returns the documents and versions as parallel arrays.
func splitAcceptances(acceptances []repository.LegalAcceptance) (documents, versions pq.StringArray) {
	for _, a := range acceptances {
		documents = append(documents, a.Document)
		versions = append(versions, a.Version)
	}
	return documents, versions
}

func (r *legalAcceptanceRepository) Accept(ctx context.Context, userID uuid.UUID, acceptances []repository.LegalAcceptance) error {
	documents, versions := splitAcceptances(acceptances)
	_, err := r.db.ExecContext(ctx, `
		INSERT INTO legal_acceptances (user_id, document, version)
		SELECT $1, a.document, a.version
		FROM unnest($2::text[], $3::text[]) AS a(document, version)
		ON CONFLICT DO NOTHING
	`, userID, documents, versions)
	return err
}

func (r *legalAcceptanceRepository) ListByUser(ctx context.Context, userID uuid.UUID) ([]repository.LegalAcceptance, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT document, version, accepted_at
		FROM legal_acceptances
		WHERE user_id = $1
		ORDER BY version
	`, userID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []repository.LegalAcceptance
	for rows.Next() {
		var a repository.LegalAcceptance
		if err := rows.Scan(&a.Document, &a.Version, &a.AcceptedAt); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (r *legalAcceptanceRepository) CountUsersMissing(ctx context.Context, required []repository.LegalAcceptance) (int, error) {
	documents, versions := splitAcceptances(required)
	var count int
	err := r.db.QueryRowContext(ctx, `
		SELECT COUNT(*)
		FROM users u
		WHERE EXISTS (
			SELECT 1
			FROM unnest($1::text[], $2::text[]) AS a(document, version)
			WHERE NOT EXISTS (
				SELECT 1
				FROM legal_acceptances l
				WHERE l.user_id = u.id AND l.document = a.document AND l.version = a.version
			)
		)
	`, documents, versions).Scan(&count)
	return count, err
}
