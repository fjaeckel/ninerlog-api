//go:build integration

package postgres_test

import (
	"context"
	"testing"

	"github.com/fjaeckel/ninerlog-api/internal/repository"
	"github.com/fjaeckel/ninerlog-api/internal/repository/postgres"
	"github.com/fjaeckel/ninerlog-api/internal/testutil"
	"github.com/google/uuid"
)

func TestLegalAcceptanceRepositoryIntegration(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test")
	}
	db := testutil.SetupTestDB(t)
	defer testutil.TeardownTestDB(t, db)

	ctx := context.Background()
	users := postgres.NewUserRepository(db)
	repo := postgres.NewLegalAcceptanceRepository(db)

	newUser := func() uuid.UUID {
		u := testutil.CreateTestUser("legal-"+uuid.NewString()+"@example.com", "Legal User", "hash")
		if err := users.Create(ctx, u); err != nil {
			t.Fatalf("create user: %v", err)
		}
		return u.ID
	}
	both := []repository.LegalAcceptance{
		{Document: "terms", Version: "2027-01-31"},
		{Document: "privacy", Version: "2027-02-01"},
	}
	pending := func() int {
		n, err := repo.CountUsersMissing(ctx, both)
		if err != nil {
			t.Fatalf("count: %v", err)
		}
		return n
	}

	before := pending()
	full, partial := newUser(), newUser()
	if err := repo.Accept(ctx, full, both); err != nil {
		t.Fatalf("accept: %v", err)
	}
	if err := repo.Accept(ctx, partial, both[:1]); err != nil {
		t.Fatalf("accept one: %v", err)
	}
	if got := pending(); got != before+1 {
		t.Errorf("pending = %d, want %d", got, before+1)
	}

	first, err := repo.ListByUser(ctx, full)
	if err != nil || len(first) != 2 || first[0].Document != "terms" {
		t.Fatalf("list = %+v, %v", first, err)
	}
	if err := repo.Accept(ctx, full, both); err != nil {
		t.Fatalf("accept again: %v", err)
	}
	again, _ := repo.ListByUser(ctx, full)
	if len(again) != 2 || !again[0].AcceptedAt.Equal(first[0].AcceptedAt) {
		t.Errorf("accepting again changed the record: %+v", again)
	}

	if err := users.Delete(ctx, full); err != nil {
		t.Fatalf("delete user: %v", err)
	}
	if left, _ := repo.ListByUser(ctx, full); len(left) != 0 {
		t.Errorf("acceptances outlived the account: %+v", left)
	}
}
