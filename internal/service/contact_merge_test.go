package service_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/fjaeckel/ninerlog-api/internal/models"
	"github.com/fjaeckel/ninerlog-api/internal/repository"
	"github.com/fjaeckel/ninerlog-api/internal/service"
	"github.com/google/uuid"
)

func TestMergeContacts(t *testing.T) {
	ctx := context.Background()
	userID := uuid.New()

	setup := func(t *testing.T) (*service.ContactService, *mockContactRepo, map[string]uuid.UUID) {
		t.Helper()
		svc, repo := setupContactServiceWithRepo()
		ids := map[string]uuid.UUID{}
		for name, owner := range map[string]uuid.UUID{
			"Hans Meier": userID, "Meier": userID, "H. Meier": userID, "Stranger": uuid.New(),
		} {
			c := &models.Contact{UserID: owner, Name: name}
			if err := svc.CreateContact(ctx, c); err != nil {
				t.Fatalf("create %s: %v", name, err)
			}
			ids[name] = c.ID
		}
		return svc, repo, ids
	}

	t.Run("passes distinct sources, options and reason on", func(t *testing.T) {
		svc, repo, ids := setup(t)
		opts := models.ContactMergeOptions{RewriteInstructorNames: true, DryRun: true}
		res, err := svc.MergeContacts(ctx, userID, ids["Hans Meier"],
			[]uuid.UUID{ids["Meier"], ids["H. Meier"], ids["Meier"]}, opts)
		if err != nil {
			t.Fatalf("MergeContacts() error = %v", err)
		}
		if res.ContactsMerged != 2 || !slices.Equal(repo.mergeSources, []uuid.UUID{ids["Meier"], ids["H. Meier"]}) {
			t.Errorf("sources = %v, merged = %d", repo.mergeSources, res.ContactsMerged)
		}
		if repo.mergeOptions != opts {
			t.Errorf("options = %+v, want %+v", repo.mergeOptions, opts)
		}
		if want := "Crew contact merged: Meier, H. Meier → Hans Meier"; repo.mergeReason != want {
			t.Errorf("reason = %q, want %q", repo.mergeReason, want)
		}
	})

	t.Run("rejections never reach the repository", func(t *testing.T) {
		svc, repo, ids := setup(t)
		target := ids["Hans Meier"]
		tests := []struct {
			name    string
			target  uuid.UUID
			sources []uuid.UUID
			want    error
		}{
			{"no sources", target, nil, service.ErrContactMergeSources},
			{"too many sources", target, make([]uuid.UUID, service.MaxContactMergeSources+1), service.ErrContactMergeSources},
			{"itself", target, []uuid.UUID{target}, service.ErrContactMergeSelf},
			{"itself among others", target, []uuid.UUID{ids["Meier"], target}, service.ErrContactMergeSelf},
			{"unknown source", target, []uuid.UUID{ids["Meier"], uuid.New()}, service.ErrContactNotFound},
			{"unknown target", uuid.New(), []uuid.UUID{ids["Meier"]}, service.ErrContactNotFound},
			{"foreign source", target, []uuid.UUID{ids["Stranger"]}, service.ErrUnauthorizedContact},
			{"foreign target", ids["Stranger"], []uuid.UUID{ids["Meier"]}, service.ErrUnauthorizedContact},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				_, err := svc.MergeContacts(ctx, userID, tt.target, tt.sources, models.ContactMergeOptions{})
				if !errors.Is(err, tt.want) {
					t.Errorf("error = %v, want %v", err, tt.want)
				}
				if repo.mergeSources != nil {
					t.Error("the repository was called")
				}
			})
		}
	})

	t.Run("a contact gone by the time of the merge is not found", func(t *testing.T) {
		svc, repo, ids := setup(t)
		repo.mergeErr = repository.ErrNotFound
		_, err := svc.MergeContacts(ctx, userID, ids["Hans Meier"], []uuid.UUID{ids["Meier"]}, models.ContactMergeOptions{})
		if !errors.Is(err, service.ErrContactNotFound) {
			t.Errorf("error = %v, want ErrContactNotFound", err)
		}
	})
}
