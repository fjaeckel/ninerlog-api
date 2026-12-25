//go:build integration

package postgres_test

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/fjaeckel/ninerlog-api/internal/models"
	"github.com/fjaeckel/ninerlog-api/internal/repository"
	"github.com/fjaeckel/ninerlog-api/internal/repository/postgres"
	"github.com/fjaeckel/ninerlog-api/internal/testutil"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type tokenFixture struct {
	session   uuid.UUID
	expiresIn time.Duration
	revokedAt *time.Duration
	rotated   bool
}

func ago(d time.Duration) *time.Duration { return &d }

func insertTokenFixture(t *testing.T, db *sql.DB, userID uuid.UUID, f tokenFixture) uuid.UUID {
	t.Helper()
	now := time.Now()
	id := uuid.New()
	var revokedAt, rotatedAt *time.Time
	if f.revokedAt != nil {
		at := now.Add(-*f.revokedAt)
		revokedAt = &at
		if f.rotated {
			rotatedAt = &at
		}
	}
	_, err := db.Exec(`
		INSERT INTO refresh_tokens (id, user_id, token_hash, expires_at, revoked, revoked_at,
			rotated_at, session_id, user_agent, ip_address)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, 'agent', '192.0.2.1')`,
		id, userID, id.String(), now.Add(f.expiresIn), f.revokedAt != nil, revokedAt, rotatedAt, f.session)
	require.NoError(t, err)
	return id
}

func countMatches(t *testing.T, db *sql.DB, query string, args ...any) int {
	t.Helper()
	var n int
	require.NoError(t, db.QueryRow(query, args...).Scan(&n))
	return n
}

func TestRetentionRepositoryIntegration(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test")
	}
	db := testutil.SetupTestDB(t)
	defer testutil.TeardownTestDB(t, db)

	ctx := context.Background()
	users := postgres.NewUserRepository(db)
	repo := postgres.NewRetentionRepository(db)
	cutoff := time.Now().Add(-24 * time.Hour)
	const week = 7 * 24 * time.Hour

	newUser := func(t *testing.T) *models.User {
		t.Helper()
		u := testutil.CreateTestUser("retention-"+uuid.NewString()+"@example.com", "Retention", "hash")
		require.NoError(t, users.Create(ctx, u))
		return u
	}

	t.Run("sessions", func(t *testing.T) {
		tests := []struct {
			name   string
			tokens []tokenFixture
			kept   bool
		}{
			{"live", []tokenFixture{{expiresIn: week}}, true},
			{"live with an old superseded token", []tokenFixture{{expiresIn: week}, {expiresIn: time.Hour, revokedAt: ago(48 * time.Hour), rotated: true}}, true},
			{"live with an expired token", []tokenFixture{{expiresIn: week}, {expiresIn: -48 * time.Hour}}, true},
			{"signed out 25 hours ago", []tokenFixture{{expiresIn: week, revokedAt: ago(25 * time.Hour)}}, false},
			{"signed out 23 hours ago", []tokenFixture{{expiresIn: week, revokedAt: ago(23 * time.Hour)}}, true},
			{"signed out recently after an old rotation", []tokenFixture{{expiresIn: week, revokedAt: ago(time.Hour)}, {expiresIn: week, revokedAt: ago(48 * time.Hour), rotated: true}}, true},
			{"expired 25 hours ago", []tokenFixture{{expiresIn: -25 * time.Hour}}, false},
			{"expired 23 hours ago", []tokenFixture{{expiresIn: -23 * time.Hour}}, true},
		}
		userID := newUser(t).ID
		sessions := make([]uuid.UUID, len(tests))
		for i, tt := range tests {
			sessions[i] = uuid.New()
			for _, f := range tt.tokens {
				f.session = sessions[i]
				insertTokenFixture(t, db, userID, f)
			}
		}

		n, err := repo.DeleteSessionsEndedBefore(ctx, cutoff)

		require.NoError(t, err)
		assert.EqualValues(t, 2, n)
		for i, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				want := 0
				if tt.kept {
					want = len(tt.tokens)
				}
				assert.Equal(t, want, countMatches(t, db, `SELECT COUNT(*) FROM refresh_tokens WHERE session_id = $1`, sessions[i]))
			})
		}
	})

	t.Run("client details are cleared from old unusable tokens only", func(t *testing.T) {
		userID := newUser(t).ID
		session := uuid.New()
		live := insertTokenFixture(t, db, userID, tokenFixture{session: session, expiresIn: week})
		recent := insertTokenFixture(t, db, userID, tokenFixture{session: session, expiresIn: week, revokedAt: ago(time.Hour), rotated: true})
		old := insertTokenFixture(t, db, userID, tokenFixture{session: session, expiresIn: week, revokedAt: ago(25 * time.Hour), rotated: true})

		_, err := repo.ClearTokenClientDetailsBefore(ctx, cutoff)

		require.NoError(t, err)
		const withDetails = `SELECT COUNT(*) FROM refresh_tokens WHERE id = $1 AND ip_address <> '' AND user_agent <> ''`
		assert.Equal(t, 1, countMatches(t, db, withDetails, live))
		assert.Equal(t, 1, countMatches(t, db, withDetails, recent))
		assert.Equal(t, 1, countMatches(t, db,
			`SELECT COUNT(*) FROM refresh_tokens WHERE id = $1 AND ip_address = '' AND user_agent = '' AND rotated_at IS NOT NULL`, old))
	})

	t.Run("email events older than the cutoff are deleted", func(t *testing.T) {
		address := uuid.NewString() + "@example.com"
		for _, age := range []time.Duration{time.Hour, 25 * time.Hour} {
			_, err := db.Exec(`INSERT INTO email_delivery_events (recipient, email_type, status, created_at)
				VALUES ($1, 'test', 'delivered', $2)`, address, time.Now().Add(-age))
			require.NoError(t, err)
		}

		_, err := repo.DeleteEmailEventsBefore(ctx, cutoff)

		require.NoError(t, err)
		assert.Equal(t, 1, countMatches(t, db, `SELECT COUNT(*) FROM email_delivery_events WHERE recipient = $1`, address))
	})

	t.Run("deleting an account deletes its email records only", func(t *testing.T) {
		emails := postgres.NewEmailDeliveryRepository(db)
		gone, other := newUser(t), newUser(t)
		for _, u := range []*models.User{gone, other} {
			require.NoError(t, emails.RecordEvent(ctx, &models.EmailDeliveryEvent{UserID: &u.ID, Recipient: u.Email, EmailType: "test", Status: "hard_bounce"}))
			require.NoError(t, emails.RecordEvent(ctx, &models.EmailDeliveryEvent{Recipient: u.Email, EmailType: "test", Status: "suppressed"}))
			require.NoError(t, emails.Suppress(ctx, u.Email, "hard_bounce", nil, ""))
		}

		require.NoError(t, users.Delete(ctx, gone.ID))

		for u, want := range map[*models.User]int{gone: 0, other: 2} {
			events, err := emails.ListEvents(ctx, u.Email, 10)
			require.NoError(t, err)
			assert.Len(t, events, want)
			suppressed, err := emails.IsSuppressed(ctx, u.Email)
			require.NoError(t, err)
			assert.Equal(t, want > 0, suppressed)
		}
		_, err := users.GetByID(ctx, gone.ID)
		assert.ErrorIs(t, err, repository.ErrNotFound)
	})
}
