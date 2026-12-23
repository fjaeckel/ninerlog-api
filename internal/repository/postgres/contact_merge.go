package postgres

import (
	"context"
	"database/sql"
	"strings"

	"github.com/fjaeckel/ninerlog-api/internal/models"
	"github.com/fjaeckel/ninerlog-api/internal/repository"
	"github.com/google/uuid"
	"github.com/lib/pq"
)

// sqlMergeSourceNames selects the normalized names of the contacts in $1.
const sqlMergeSourceNames = `SELECT LOWER(TRIM(s.name)) FROM contacts s WHERE s.id = ANY($1)`

// sqlMergeSourceCrew matches crew rows cm belonging to the contacts in $1:
// linked to one, or unlinked and logged under its name.
const sqlMergeSourceCrew = `(cm.contact_id = ANY($1)
	OR (cm.contact_id IS NULL AND LOWER(TRIM(cm.name)) IN (` + sqlMergeSourceNames + `)))`

// Merge folds the source contacts into the target and deletes them, in one
// transaction. Crew rows of unsigned flights take the target's name; signed
// flights keep every name and only have their crew links moved. ErrNotFound
// is returned unless the user owns the target and every source. sourceIDs
// must be distinct and must not contain targetID.
func (r *ContactRepository) Merge(ctx context.Context, userID, targetID uuid.UUID, sourceIDs []uuid.UUID, opts models.ContactMergeOptions, reason string) (*models.ContactMergeResult, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback() //nolint:errcheck // no-op after a successful Commit

	change := repository.ChangeContext{Source: repository.ChangeSourceContactRename, Reason: &reason}
	if err := applyChangeContext(repository.WithChangeContext(ctx, change), tx); err != nil {
		return nil, err
	}

	target, sources, err := lockMergeContacts(ctx, tx, userID, targetID, sourceIDs)
	if err != nil {
		return nil, err
	}
	ids := pq.Array(sourceIDs)

	unsigned, signed, err := lockMergeFlights(ctx, tx, userID, ids, opts.RewriteInstructorNames)
	if err != nil {
		return nil, err
	}
	result := &models.ContactMergeResult{
		Contact:              target,
		ContactsMerged:       len(sources),
		FlightsUpdated:       len(unsigned),
		SignedFlightsSkipped: len(signed),
		DryRun:               opts.DryRun,
	}

	result.CrewEntriesUpdated, err = execCount(ctx, tx, `
		UPDATE flight_crew_members cm
		SET contact_id = $2, name = $3
		WHERE cm.flight_id = ANY($4) AND `+sqlMergeSourceCrew,
		ids, targetID, target.Name, pq.Array(unsigned))
	if err != nil {
		return nil, err
	}

	// Entries repeating the target in one role on one flight.
	if _, err := tx.ExecContext(ctx, `
		DELETE FROM flight_crew_members dup
		USING flight_crew_members keep
		WHERE dup.flight_id = ANY($1)
		  AND dup.contact_id = $2
		  AND keep.flight_id = dup.flight_id
		  AND keep.contact_id = dup.contact_id
		  AND keep.role = dup.role
		  AND LOWER(TRIM(keep.name)) = LOWER(TRIM(dup.name))
		  AND keep.id < dup.id`,
		pq.Array(unsigned), targetID); err != nil {
		return nil, err
	}

	if opts.RewriteInstructorNames {
		result.InstructorNamesUpdated, err = execCount(ctx, tx, `
			UPDATE flights f
			SET instructor_name = $2
			WHERE f.id = ANY($3) AND LOWER(TRIM(f.instructor_name)) IN (`+sqlMergeSourceNames+`)`,
			ids, target.Name, pq.Array(unsigned))
		if err != nil {
			return nil, err
		}
	}

	// Signed flights: the link only.
	if _, err := tx.ExecContext(ctx, `
		UPDATE flight_crew_members cm
		SET contact_id = $2
		WHERE cm.flight_id = ANY($3) AND `+sqlMergeSourceCrew,
		ids, targetID, pq.Array(signed)); err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE flight_signatures SET contact_id = $2 WHERE contact_id = ANY($1)`,
		ids, targetID); err != nil {
		return nil, err
	}

	// Delta sync picks up every flight whose crew link moved.
	if _, err := tx.ExecContext(ctx,
		`UPDATE flights SET updated_at = NOW() WHERE id = ANY($1)`,
		pq.Array(append(unsigned, signed...))); err != nil {
		return nil, err
	}

	for _, s := range sources {
		target.Email = fillBlank(target.Email, s.Email)
		target.Phone = fillBlank(target.Phone, s.Phone)
		target.Notes = fillBlank(target.Notes, s.Notes)
	}
	if err := (&ContactRepository{tx: tx}).Update(ctx, target); err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM contacts WHERE id = ANY($1)`, ids); err != nil {
		return nil, err
	}

	if opts.DryRun {
		return result, nil
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return result, nil
}

// lockMergeContacts locks and returns the target and the sources, the latter
// in the order of sourceIDs.
func lockMergeContacts(ctx context.Context, tx *sql.Tx, userID, targetID uuid.UUID, sourceIDs []uuid.UUID) (*models.Contact, []*models.Contact, error) {
	all := append([]uuid.UUID{targetID}, sourceIDs...)
	rows, err := tx.QueryContext(ctx, `
		SELECT `+contactColumns+` FROM contacts
		WHERE user_id = $1 AND id = ANY($2)
		ORDER BY id FOR UPDATE`, userID, pq.Array(all))
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = rows.Close() }()

	byID := make(map[uuid.UUID]*models.Contact, len(all))
	for rows.Next() {
		c, err := scanContact(rows)
		if err != nil {
			return nil, nil, err
		}
		byID[c.ID] = c
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}

	found := make([]*models.Contact, len(all))
	for i, id := range all {
		c, ok := byID[id]
		if !ok {
			return nil, nil, repository.ErrNotFound
		}
		found[i] = c
	}
	return found[0], found[1:], nil
}

// lockMergeFlights locks the user's flights that name one of the source
// contacts and returns their ids, split by whether they are signed.
func lockMergeFlights(ctx context.Context, tx *sql.Tx, userID uuid.UUID, sourceIDs any, instructorNames bool) (unsigned, signed []uuid.UUID, err error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT f.id, f.signature_id IS NOT NULL
		FROM flights f
		WHERE f.user_id = $2
		  AND (EXISTS (SELECT 1 FROM flight_crew_members cm WHERE cm.flight_id = f.id AND `+sqlMergeSourceCrew+`)
		    OR ($3 AND LOWER(TRIM(f.instructor_name)) IN (`+sqlMergeSourceNames+`)))
		ORDER BY f.id FOR UPDATE OF f`, sourceIDs, userID, instructorNames)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var id uuid.UUID
		var isSigned bool
		if err := rows.Scan(&id, &isSigned); err != nil {
			return nil, nil, err
		}
		if isSigned {
			signed = append(signed, id)
		} else {
			unsigned = append(unsigned, id)
		}
	}
	return unsigned, signed, rows.Err()
}

// execCount runs a statement and returns the number of rows it affected.
func execCount(ctx context.Context, db queryExecer, query string, args ...any) (int, error) {
	res, err := db.ExecContext(ctx, query, args...)
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	return int(n), err
}

// fillBlank returns current, or candidate when current is nil or blank and
// candidate is not.
func fillBlank(current, candidate *string) *string {
	if current != nil && strings.TrimSpace(*current) != "" {
		return current
	}
	if candidate != nil && strings.TrimSpace(*candidate) != "" {
		return candidate
	}
	return current
}
