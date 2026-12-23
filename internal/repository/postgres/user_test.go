package postgres

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/fjaeckel/ninerlog-api/internal/models"
	"github.com/fjaeckel/ninerlog-api/internal/repository"
	"github.com/google/uuid"
	"github.com/lib/pq"
)

func TestUserCreate(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("Failed to create mock: %v", err)
	}
	defer func() { _ = db.Close() }()

	repo := NewUserRepository(db)
	ctx := context.Background()

	user := &models.User{
		Email:        "test@example.com",
		PasswordHash: "hashed_password",
		Name:         "Test User",
		CreatedAt:    time.Now(),
		UpdatedAt:    time.Now(),
	}

	mock.ExpectExec("INSERT INTO users").
		WithArgs(sqlmock.AnyArg(), user.Email, user.PasswordHash, user.Name, user.EmailVerified, "en", user.CreatedAt, user.UpdatedAt).
		WillReturnResult(sqlmock.NewResult(1, 1))

	err = repo.Create(ctx, user)
	if err != nil {
		t.Errorf("Create() error = %v", err)
	}

	if err := mock.ExpectationsWereMet(); err != nil {
		t.Errorf("Unfulfilled expectations: %v", err)
	}
}

func TestUserGetByEmail(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("Failed to create mock: %v", err)
	}
	defer func() { _ = db.Close() }()

	repo := NewUserRepository(db)
	ctx := context.Background()

	rows := sqlmock.NewRows([]string{"id", "email", "password_hash", "name", "email_verified", "two_factor_enabled", "two_factor_secret", "recovery_codes", "failed_login_attempts", "locked_until", "disabled", "is_admin", "last_login_at", "time_display_format", "date_format", "clock_format", "logbook_terms", "decimal_separator", "preferred_locale", "recency_per_model", "recency_per_registration", "flight_list_column_mode", "flight_list_columns", "created_at", "updated_at", "default_flight_time_method", "home_airport"}).
		AddRow(uuid.New(), "test@example.com", "hashed_password", "Test User", true, false, nil, nil, 0, nil, false, false, nil, "hm", "DD.MM.YYYY", "24h", "localized", "comma", "en", true, false, "auto", pq.StringArray{}, time.Now(), time.Now(), "block", nil)

	mock.ExpectQuery("SELECT (.+) FROM users WHERE email").
		WithArgs("test@example.com").
		WillReturnRows(rows)

	user, err := repo.GetByEmail(ctx, "test@example.com")
	if err != nil {
		t.Fatalf("GetByEmail() error = %v", err)
	}
	if user.Email != "test@example.com" {
		t.Errorf("Email = %s, want test@example.com", user.Email)
	}

	if err := mock.ExpectationsWereMet(); err != nil {
		t.Errorf("Unfulfilled expectations: %v", err)
	}
}

func TestUserGetByEmailNotFound(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("Failed to create mock: %v", err)
	}
	defer func() { _ = db.Close() }()

	repo := NewUserRepository(db)
	ctx := context.Background()

	mock.ExpectQuery("SELECT (.+) FROM users WHERE email").
		WithArgs("notfound@example.com").
		WillReturnError(sql.ErrNoRows)

	_, err = repo.GetByEmail(ctx, "notfound@example.com")
	if !errors.Is(err, repository.ErrNotFound) {
		t.Errorf("Expected ErrNotFound, got %v", err)
	}

	if err := mock.ExpectationsWereMet(); err != nil {
		t.Errorf("Unfulfilled expectations: %v", err)
	}
}

func TestUserUpdate(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("Failed to create mock: %v", err)
	}
	defer func() { _ = db.Close() }()

	repo := NewUserRepository(db)
	ctx := context.Background()

	user := &models.User{
		ID:               uuid.New(),
		Email:            "updated@example.com",
		PasswordHash:     "new_hashed_password",
		Name:             "Updated User",
		TwoFactorEnabled: false,
		TwoFactorSecret:  nil,
		RecoveryCodes:    nil,
		UpdatedAt:        time.Now(),
	}

	mock.ExpectExec("UPDATE users").
		WithArgs(user.Email, user.PasswordHash, user.Name, user.TwoFactorEnabled, user.TwoFactorSecret, user.RecoveryCodes, user.Disabled, user.LastLoginAt, user.TimeDisplayFormat, user.DateFormat, user.DecimalSeparator, user.PreferredLocale, user.RecencyPerModel, user.RecencyPerRegistration, models.FlightListColumnModeAuto, pq.StringArray{}, user.EmailVerified, user.UpdatedAt, models.ClockFormat24h, models.LogbookTermsLocalized, user.ID, models.FlightTimeBlock, user.HomeAirport).
		WillReturnResult(sqlmock.NewResult(0, 1))

	err = repo.Update(ctx, user)
	if err != nil {
		t.Errorf("Update() error = %v", err)
	}

	if err := mock.ExpectationsWereMet(); err != nil {
		t.Errorf("Unfulfilled expectations: %v", err)
	}
}

func TestUserDelete(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("Failed to create mock: %v", err)
	}
	defer func() { _ = db.Close() }()

	repo := NewUserRepository(db)
	ctx := context.Background()

	userID := uuid.New()

	mock.ExpectExec("DELETE FROM users WHERE id").
		WithArgs(userID).
		WillReturnResult(sqlmock.NewResult(0, 1))

	err = repo.Delete(ctx, userID)
	if err != nil {
		t.Errorf("Delete() error = %v", err)
	}

	if err := mock.ExpectationsWereMet(); err != nil {
		t.Errorf("Unfulfilled expectations: %v", err)
	}
}

func TestUserClaimLoginAttempt(t *testing.T) {
	for _, tc := range []struct {
		name    string
		rows    int64
		claimed bool
	}{
		{"unlocked account", 1, true},
		{"locked account", 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			if err != nil {
				t.Fatalf("Failed to create mock: %v", err)
			}
			defer func() { _ = db.Close() }()

			repo := NewUserRepository(db)
			id := uuid.New()
			now := time.Now()
			until := now.Add(15 * time.Minute)

			mock.ExpectExec(`UPDATE users\s+SET failed_login_attempts = CASE .* WHERE id = \$2 AND \(locked_until IS NULL OR locked_until <= \$1\)`).
				WithArgs(now, id, 5, until).
				WillReturnResult(sqlmock.NewResult(0, tc.rows))

			claimed, err := repo.ClaimLoginAttempt(context.Background(), id, now, 5, until)
			if err != nil {
				t.Fatalf("ClaimLoginAttempt: %v", err)
			}
			if claimed != tc.claimed {
				t.Errorf("claimed = %v, want %v", claimed, tc.claimed)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Error(err)
			}
		})
	}
}

func TestUserClaimReauthAttempt(t *testing.T) {
	for _, tc := range []struct {
		name    string
		rows    int64
		claimed bool
	}{
		{"unlocked account", 1, true},
		{"locked account", 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			if err != nil {
				t.Fatalf("Failed to create mock: %v", err)
			}
			defer func() { _ = db.Close() }()

			repo := NewUserRepository(db)
			id := uuid.New()
			now := time.Now()
			until := now.Add(15 * time.Minute)

			mock.ExpectExec(`UPDATE users\s+SET reauth_failed_attempts = CASE .* WHERE id = \$2 AND \(reauth_locked_until IS NULL OR reauth_locked_until <= \$1\)`).
				WithArgs(now, id, 5, until).
				WillReturnResult(sqlmock.NewResult(0, tc.rows))

			claimed, err := repo.ClaimReauthAttempt(context.Background(), id, now, 5, until)
			if err != nil {
				t.Fatalf("ClaimReauthAttempt: %v", err)
			}
			if claimed != tc.claimed {
				t.Errorf("claimed = %v, want %v", claimed, tc.claimed)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Error(err)
			}
		})
	}
}
