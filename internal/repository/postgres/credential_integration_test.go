//go:build integration

package postgres_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/fjaeckel/ninerlog-api/internal/models"
	"github.com/fjaeckel/ninerlog-api/internal/repository"
	"github.com/fjaeckel/ninerlog-api/internal/repository/postgres"
	"github.com/fjaeckel/ninerlog-api/internal/testutil"
	"github.com/google/uuid"
)

// TestCredentialRepositoryUpdateIntegration covers Update matching on both
// the credential ID and its owner.
func TestCredentialRepositoryUpdateIntegration(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test")
	}

	db := testutil.SetupTestDB(t)
	defer testutil.TeardownTestDB(t, db)

	ctx := context.Background()
	userRepo := postgres.NewUserRepository(db)
	repo := postgres.NewCredentialRepository(db)

	newUser := func(t *testing.T) uuid.UUID {
		t.Helper()
		u := testutil.CreateTestUser("cred-"+uuid.NewString()+"@example.com", "Cred User", "hash")
		if err := userRepo.Create(ctx, u); err != nil {
			t.Fatalf("create user: %v", err)
		}
		return u.ID
	}

	owner := newUser(t)
	other := newUser(t)

	cred := &models.Credential{
		UserID: owner, CredentialType: models.CredentialTypeEASAClass2Medical,
		IssueDate: time.Now().AddDate(-1, 0, 0), IssuingAuthority: "LBA",
	}
	if err := repo.Create(ctx, cred); err != nil {
		t.Fatalf("create credential: %v", err)
	}

	t.Run("owner", func(t *testing.T) {
		update := *cred
		update.IssuingAuthority = "BAZL"
		if err := repo.Update(ctx, &update); err != nil {
			t.Fatalf("update: %v", err)
		}
		stored, err := repo.GetByID(ctx, cred.ID)
		if err != nil {
			t.Fatalf("reload: %v", err)
		}
		if stored.IssuingAuthority != "BAZL" {
			t.Fatalf("issuing authority = %q, want BAZL", stored.IssuingAuthority)
		}
	})

	t.Run("other user", func(t *testing.T) {
		update := *cred
		update.UserID = other
		update.IssuingAuthority = "FAA"
		if err := repo.Update(ctx, &update); !errors.Is(err, repository.ErrNotFound) {
			t.Fatalf("update err = %v, want ErrNotFound", err)
		}
		stored, err := repo.GetByID(ctx, cred.ID)
		if err != nil {
			t.Fatalf("reload: %v", err)
		}
		if stored.IssuingAuthority != "BAZL" {
			t.Fatalf("issuing authority = %q, want BAZL unchanged", stored.IssuingAuthority)
		}
	})
}
