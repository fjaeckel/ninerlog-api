package service

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/fjaeckel/ninerlog-api/internal/legal"
	"github.com/fjaeckel/ninerlog-api/internal/repository"
	"github.com/google/uuid"
)

type fakeLegalRepo struct {
	rows  map[uuid.UUID][]repository.LegalAcceptance
	lists int
	err   error
}

func (f *fakeLegalRepo) Accept(_ context.Context, userID uuid.UUID, acceptances []repository.LegalAcceptance) error {
	for _, a := range acceptances {
		a.AcceptedAt = time.Now()
		f.rows[userID] = append(f.rows[userID], a)
	}
	return f.err
}

func (f *fakeLegalRepo) ListByUser(_ context.Context, userID uuid.UUID) ([]repository.LegalAcceptance, error) {
	f.lists++
	return f.rows[userID], f.err
}

func (f *fakeLegalRepo) CountUsersMissing(_ context.Context, required []repository.LegalAcceptance) (int, error) {
	return len(required), f.err
}

func newTestLegalService(t *testing.T, today string) (*LegalService, *fakeLegalRepo) {
	t.Helper()
	root := t.TempDir()
	for name, body := range map[string]string{
		"terms/2027-01-01.en.md":   "# Terms\n\nUse it.",
		"privacy/2027-01-01.en.md": "# Privacy\n\nLogs stay 14 days.",
		"privacy/2027-02-01.en.md": "# Privacy\n\nLogs stay 7 days.",
		"privacy/2027-03-01.en.md": "# Privacy\n\nLogs stay 1 day.",
	} {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	library, err := legal.Load(root)
	if err != nil {
		t.Fatal(err)
	}
	repo := &fakeLegalRepo{rows: map[uuid.UUID][]repository.LegalAcceptance{}}
	svc := NewLegalService(library, repo)
	setLegalDay(svc, today)
	return svc, repo
}

func setLegalDay(s *LegalService, today string) {
	now, _ := time.Parse(time.DateOnly, today)
	s.now = func() time.Time { return now }
}

func TestLegalService_NewVersionAsksAgainFromLastAccepted(t *testing.T) {
	ctx, user := context.Background(), uuid.New()
	svc, _ := newTestLegalService(t, "2027-01-15")

	if required, err := svc.AcceptanceRequired(ctx, user); err != nil || !required {
		t.Fatalf("before accepting: %v, %v", required, err)
	}
	first := []legal.Ref{{Type: legal.Terms, Version: "2027-01-01"}, {Type: legal.Privacy, Version: "2027-01-01"}}
	if !svc.CoversCurrent(first) || svc.CoversCurrent(first[:1]) {
		t.Error("CoversCurrent must need every current document")
	}
	if err := svc.Accept(ctx, user, first); err != nil {
		t.Fatal(err)
	}
	if required, _ := svc.AcceptanceRequired(ctx, user); required {
		t.Fatal("still required after accepting")
	}

	// Two versions later, only the privacy policy is open, compared with the
	// version accepted last.
	setLegalDay(svc, "2027-03-02")
	if required, _ := svc.AcceptanceRequired(ctx, user); !required {
		t.Fatal("a new version was not asked for")
	}
	statuses, _, err := svc.Status(ctx, user)
	if err != nil || len(statuses) != 2 {
		t.Fatalf("Status = %+v, %v", statuses, err)
	}
	if statuses[0].AcceptedAt == nil || statuses[1].AcceptedAt != nil || statuses[1].PreviousVersion != "2027-01-01" {
		t.Errorf("unexpected statuses: %+v", statuses)
	}
	if err := svc.Accept(ctx, user, []legal.Ref{{Type: legal.Privacy, Version: "2027-02-01"}}); !errors.Is(err, ErrLegalVersionOutdated) {
		t.Errorf("accepting a skipped version: %v, want ErrLegalVersionOutdated", err)
	}
}

func TestLegalService_RemembersOnlyCompleteAcceptance(t *testing.T) {
	ctx, user := context.Background(), uuid.New()
	svc, repo := newTestLegalService(t, "2027-01-15")
	for range 2 {
		_, _ = svc.AcceptanceRequired(ctx, user)
	}
	if repo.lists != 2 {
		t.Errorf("a missing acceptance was cached: %d lookups, want 2", repo.lists)
	}
	_ = svc.Accept(ctx, user, svc.Current())
	for range 3 {
		_, _ = svc.AcceptanceRequired(ctx, user)
	}
	if repo.lists != 3 {
		t.Errorf("a complete acceptance was not cached: %d lookups, want 3", repo.lists)
	}
	repo.err = errors.New("db down")
	if _, err := svc.AcceptanceRequired(ctx, uuid.New()); err == nil {
		t.Error("a lookup failure was swallowed")
	}
}

func TestLegalService_HidesFutureVersions(t *testing.T) {
	svc, _ := newTestLegalService(t, "2027-02-10")
	doc, versions, err := svc.Document(legal.Privacy, "", "de")
	if err != nil || doc.Version != "2027-02-01" || len(versions) != 2 {
		t.Errorf("Document = %+v, %v, %v", doc, versions, err)
	}
	if _, _, err := svc.Document(legal.Privacy, "2027-03-01", "en"); !errors.Is(err, ErrLegalDocumentNotFound) {
		t.Errorf("future version: %v, want not found", err)
	}
	if _, err := svc.Changes(legal.Privacy, "2027-01-01", "2027-03-01", "en"); !errors.Is(err, ErrLegalDocumentNotFound) {
		t.Errorf("changes to a future version: %v, want not found", err)
	}
	if diff, err := svc.Changes(legal.Privacy, "2027-01-01", "", "en"); err != nil || diff.To != "2027-02-01" || len(diff.Changes) != 1 {
		t.Errorf("Changes = %+v, %v", diff, err)
	}
}

func TestLegalService_NilRequiresNothing(t *testing.T) {
	var svc *LegalService
	ctx := context.Background()
	if required, err := svc.AcceptanceRequired(ctx, uuid.New()); required || err != nil {
		t.Errorf("AcceptanceRequired = %v, %v", required, err)
	}
	if !svc.CoversCurrent(nil) {
		t.Error("CoversCurrent must hold without documents")
	}
	if err := svc.Accept(ctx, uuid.New(), nil); err != nil {
		t.Error(err)
	}
	if _, _, err := svc.Document(legal.Terms, "", "en"); !errors.Is(err, ErrLegalDocumentNotFound) {
		t.Errorf("Document: %v", err)
	}
}
