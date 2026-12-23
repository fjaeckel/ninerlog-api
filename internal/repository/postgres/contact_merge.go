package postgres

import (
	"context"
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

// sqlMergeSourcePIC matches flights f whose stored PIC name is a source's.
const sqlMergeSourcePIC = `LOWER(TRIM(f.pic_name)) IN (` + sqlMergeSourceNames + `)`

// sqlMergeSourceInstructor matches flights f whose free-text instructor name
// is a source's.
const sqlMergeSourceInstructor = `LOWER(TRIM(f.instructor_name)) IN (` + sqlMergeSourceNames + `)`

// Merge folds the source contacts into the target and deletes them, in one
// transaction. Crew rows and PIC names of unsigned flights take the target's
// name; signed flights keep every name and only have their crew links moved.
// ErrNotFound is returned unless the user owns the target and every source.
// sourceIDs must be distinct and must not contain targetID. A dry run only
// reads.
func (r *ContactRepository) Merge(ctx context.Context, userID, targetID uuid.UUID, sourceIDs []uuid.UUID, opts models.ContactMergeOptions, reason string) (*models.ContactMergeResult, error) {
	if opts.DryRun {
		return r.previewMerge(ctx, userID, targetID, sourceIDs, opts)
	}

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback() //nolint:errcheck // no-op after a successful Commit

	change := repository.ChangeContext{Source: repository.ChangeSourceContactRename, Reason: &reason}
	if err := applyChangeContext(repository.WithChangeContext(ctx, change), tx); err != nil {
		return nil, err
	}

	// Flights lock before contacts, as in a flight update; the second pass
	// covers flights committed before the contacts were locked.
	if _, _, err := mergeFlights(ctx, tx, userID, sourceIDs, opts, true); err != nil {
		return nil, err
	}
	target, sources, err := mergeContacts(ctx, tx, userID, targetID, sourceIDs, true)
	if err != nil {
		return nil, err
	}
	unsigned, signed, err := mergeFlights(ctx, tx, userID, sourceIDs, opts, true)
	if err != nil {
		return nil, err
	}
	result := newMergeResult(target, sources, unsigned, signed)
	ids, unsignedIDs, signedIDs := pq.Array(sourceIDs), pq.Array(unsigned), pq.Array(signed)

	result.CrewEntriesUpdated, err = execCount(ctx, tx, `
		UPDATE flight_crew_members cm
		SET contact_id = $2, name = $3
		WHERE cm.flight_id = ANY($4) AND `+sqlMergeSourceCrew,
		ids, targetID, target.Name, unsignedIDs)
	if err != nil {
		return nil, err
	}

	// Unlinked entries already under the target's name.
	if _, err := tx.ExecContext(ctx, `
		UPDATE flight_crew_members
		SET contact_id = $1
		WHERE flight_id = ANY($2) AND contact_id IS NULL AND LOWER(TRIM(name)) = LOWER(TRIM($3))`,
		targetID, unsignedIDs, target.Name); err != nil {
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
		unsignedIDs, targetID); err != nil {
		return nil, err
	}

	result.PICNamesUpdated, err = execCount(ctx, tx,
		`UPDATE flights f SET pic_name = $2 WHERE f.id = ANY($3) AND `+sqlMergeSourcePIC,
		ids, target.Name, unsignedIDs)
	if err != nil {
		return nil, err
	}
	if opts.RewriteInstructorNames {
		result.InstructorNamesUpdated, err = execCount(ctx, tx,
			`UPDATE flights f SET instructor_name = $2 WHERE f.id = ANY($3) AND `+sqlMergeSourceInstructor,
			ids, target.Name, unsignedIDs)
		if err != nil {
			return nil, err
		}
	}

	// Signed flights: the link only.
	if _, err := tx.ExecContext(ctx, `
		UPDATE flight_crew_members cm
		SET contact_id = $2
		WHERE cm.flight_id = ANY($3) AND `+sqlMergeSourceCrew,
		ids, targetID, signedIDs); err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE flight_signatures SET contact_id = $2 WHERE contact_id = ANY($1)`,
		ids, targetID); err != nil {
		return nil, err
	}

	// Delta sync picks up every flight whose crew link moved.
	if _, err := tx.ExecContext(ctx,
		`UPDATE flights SET updated_at = NOW() WHERE id = ANY($1) OR id = ANY($2)`,
		unsignedIDs, signedIDs); err != nil {
		return nil, err
	}

	if err := (&ContactRepository{tx: tx}).Update(ctx, target); err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM contacts WHERE id = ANY($1)`, ids); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return result, nil
}

// previewMerge returns what Merge would, without writing or locking.
func (r *ContactRepository) previewMerge(ctx context.Context, userID, targetID uuid.UUID, sourceIDs []uuid.UUID, opts models.ContactMergeOptions) (*models.ContactMergeResult, error) {
	db := r.conn()
	target, sources, err := mergeContacts(ctx, db, userID, targetID, sourceIDs, false)
	if err != nil {
		return nil, err
	}
	unsigned, signed, err := mergeFlights(ctx, db, userID, sourceIDs, opts, false)
	if err != nil {
		return nil, err
	}
	result := newMergeResult(target, sources, unsigned, signed)
	result.DryRun = true
	err = db.QueryRowContext(ctx, `
		SELECT
			(SELECT COUNT(*) FROM flight_crew_members cm WHERE cm.flight_id = ANY($2) AND `+sqlMergeSourceCrew+`),
			(SELECT COUNT(*) FROM flights f WHERE f.id = ANY($2) AND `+sqlMergeSourcePIC+`),
			(SELECT COUNT(*) FROM flights f WHERE $3 AND f.id = ANY($2) AND `+sqlMergeSourceInstructor+`)`,
		pq.Array(sourceIDs), pq.Array(unsigned), opts.RewriteInstructorNames,
	).Scan(&result.CrewEntriesUpdated, &result.PICNamesUpdated, &result.InstructorNamesUpdated)
	if err != nil {
		return nil, err
	}
	return result, nil
}

// newMergeResult fills the target's blank fields from the sources and returns
// the counts known from the flights alone.
func newMergeResult(target *models.Contact, sources []*models.Contact, unsigned, signed []uuid.UUID) *models.ContactMergeResult {
	for _, s := range sources {
		target.Email = fillBlank(target.Email, s.Email)
		target.Phone = fillBlank(target.Phone, s.Phone)
		target.Notes = fillBlank(target.Notes, s.Notes)
	}
	return &models.ContactMergeResult{
		Contact:              target,
		ContactsMerged:       len(sources),
		FlightsUpdated:       len(unsigned),
		SignedFlightsSkipped: len(signed),
	}
}

// mergeContacts returns the target and the sources, the latter in the order
// of sourceIDs, locking them when lock is set.
func mergeContacts(ctx context.Context, db queryExecer, userID, targetID uuid.UUID, sourceIDs []uuid.UUID, lock bool) (*models.Contact, []*models.Contact, error) {
	all := append([]uuid.UUID{targetID}, sourceIDs...)
	query := `SELECT ` + contactColumns + ` FROM contacts WHERE user_id = $1 AND id = ANY($2) ORDER BY id`
	if lock {
		query += ` FOR UPDATE`
	}
	rows, err := db.QueryContext(ctx, query, userID, pq.Array(all))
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

// mergeFlights returns the ids of the user's flights that name one of the
// source contacts, split by whether they are signed, locking them when lock
// is set.
func mergeFlights(ctx context.Context, db queryExecer, userID uuid.UUID, sourceIDs []uuid.UUID, opts models.ContactMergeOptions, lock bool) (unsigned, signed []uuid.UUID, err error) {
	query := `
		SELECT f.id, f.signature_id IS NOT NULL
		FROM flights f
		WHERE f.user_id = $2
		  AND (EXISTS (SELECT 1 FROM flight_crew_members cm WHERE cm.flight_id = f.id AND ` + sqlMergeSourceCrew + `)
		    OR ` + sqlMergeSourcePIC + `
		    OR ($3 AND ` + sqlMergeSourceInstructor + `))
		ORDER BY f.id`
	if lock {
		query += ` FOR UPDATE OF f`
	}
	rows, err := db.QueryContext(ctx, query, pq.Array(sourceIDs), userID, opts.RewriteInstructorNames)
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

// SharedFlightPairs returns the pairs of the user's contacts that are crew on
// the same flight. An unlinked crew row counts for the contact of its name.
func (r *ContactRepository) SharedFlightPairs(ctx context.Context, userID uuid.UUID) (map[repository.ContactPair]bool, error) {
	rows, err := r.conn().QueryContext(ctx, `
		WITH crew AS (
			SELECT cm.flight_id, COALESCE(cm.contact_id, c.id) AS contact_id
			FROM flights f
			JOIN flight_crew_members cm ON cm.flight_id = f.id
			LEFT JOIN contacts c
				ON cm.contact_id IS NULL AND c.user_id = f.user_id
				AND LOWER(TRIM(c.name)) = LOWER(TRIM(cm.name))
			WHERE f.user_id = $1
		)
		SELECT DISTINCT a.contact_id, b.contact_id
		FROM crew a
		JOIN crew b ON b.flight_id = a.flight_id AND a.contact_id < b.contact_id`, userID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	pairs := make(map[repository.ContactPair]bool)
	for rows.Next() {
		var a, b uuid.UUID
		if err := rows.Scan(&a, &b); err != nil {
			return nil, err
		}
		pairs[repository.NewContactPair(a, b)] = true
	}
	return pairs, rows.Err()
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
