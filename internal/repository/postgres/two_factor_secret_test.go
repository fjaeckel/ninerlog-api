package postgres

import (
	"context"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
)

func TestTwoFactorSecretListWithoutPrefix(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("Failed to create mock: %v", err)
	}
	defer func() { _ = db.Close() }()

	repo := NewTwoFactorSecretRepository(db)
	after := uuid.New()
	id := uuid.New()

	mock.ExpectQuery(`SELECT id, two_factor_secret\s+FROM users\s+WHERE two_factor_secret IS NOT NULL\s+AND left\(two_factor_secret, length\(\$1\)\) <> \$1\s+AND id > \$2\s+ORDER BY id\s+LIMIT \$3`).
		WithArgs("enc:v1:", after, 50).
		WillReturnRows(sqlmock.NewRows([]string{"id", "two_factor_secret"}).AddRow(id, "PLAINSECRET"))

	got, err := repo.ListWithoutPrefix(context.Background(), "enc:v1:", after, 50)
	if err != nil {
		t.Fatalf("ListWithoutPrefix: %v", err)
	}
	if len(got) != 1 || got[0].UserID != id || got[0].Secret != "PLAINSECRET" {
		t.Errorf("got %+v", got)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Error(err)
	}
}

func TestTwoFactorSecretCountWithoutPrefix(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("Failed to create mock: %v", err)
	}
	defer func() { _ = db.Close() }()

	mock.ExpectQuery(`SELECT COUNT\(\*\)\s+FROM users\s+WHERE two_factor_secret IS NOT NULL\s+AND left\(two_factor_secret, length\(\$1\)\) <> \$1`).
		WithArgs("enc:v1:").
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(4))

	n, err := NewTwoFactorSecretRepository(db).CountWithoutPrefix(context.Background(), "enc:v1:")
	if err != nil || n != 4 {
		t.Errorf("CountWithoutPrefix = %d, %v; want 4", n, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Error(err)
	}
}

func TestTwoFactorSecretReplace(t *testing.T) {
	for _, tc := range []struct {
		name     string
		rows     int64
		replaced bool
	}{
		{"value unchanged", 1, true},
		{"value changed since read", 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			if err != nil {
				t.Fatalf("Failed to create mock: %v", err)
			}
			defer func() { _ = db.Close() }()

			id := uuid.New()
			mock.ExpectExec(`UPDATE users\s+SET two_factor_secret = \$3, updated_at = NOW\(\)\s+WHERE id = \$1 AND two_factor_secret = \$2`).
				WithArgs(id, "PLAIN", "enc:v1:CIPHER").
				WillReturnResult(sqlmock.NewResult(0, tc.rows))

			ok, err := NewTwoFactorSecretRepository(db).Replace(context.Background(), id, "PLAIN", "enc:v1:CIPHER")
			if err != nil {
				t.Fatalf("Replace: %v", err)
			}
			if ok != tc.replaced {
				t.Errorf("replaced = %v, want %v", ok, tc.replaced)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Error(err)
			}
		})
	}
}

func TestTwoFactorSecretCountWithPrefix(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("Failed to create mock: %v", err)
	}
	defer func() { _ = db.Close() }()

	mock.ExpectQuery(`SELECT COUNT\(\*\)\s+FROM users\s+WHERE left\(two_factor_secret, length\(\$1\)\) = \$1`).
		WithArgs("enc:v1:").
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(2))

	n, err := NewTwoFactorSecretRepository(db).CountWithPrefix(context.Background(), "enc:v1:")
	if err != nil || n != 2 {
		t.Errorf("CountWithPrefix = %d, %v; want 2", n, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Error(err)
	}
}
