package service

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/fjaeckel/ninerlog-api/internal/legal"
	"github.com/fjaeckel/ninerlog-api/internal/repository"
	"github.com/google/uuid"
)

var (
	// ErrLegalVersionOutdated marks an acceptance of a version that is not the
	// current one.
	ErrLegalVersionOutdated = errors.New("legal document version is not current")
	// ErrLegalDocumentNotFound marks an unknown document or version.
	ErrLegalDocumentNotFound = legal.ErrNotFound
)

// LegalDocumentStatus is a user's position on one current document.
type LegalDocumentStatus struct {
	legal.Ref
	// AcceptedAt is nil until the current version is accepted.
	AcceptedAt *time.Time
	// PreviousVersion is the version accepted last, empty when the current one
	// is accepted or none ever was.
	PreviousVersion string
}

// LegalService serves the operator's legal documents and records who accepted
// which version. A nil service publishes no documents and requires nothing.
type LegalService struct {
	library *legal.Library
	repo    repository.LegalAcceptanceRepository
	now     func() time.Time
	// upToDate holds, per user ID, the current versions known to be accepted.
	upToDate sync.Map
}

// NewLegalService creates the service.
func NewLegalService(library *legal.Library, repo repository.LegalAcceptanceRepository) *LegalService {
	return &LegalService{library: library, repo: repo, now: time.Now}
}

// Current returns the current version of each published document.
func (s *LegalService) Current() []legal.Ref {
	if s == nil {
		return nil
	}
	return s.library.Current(s.now())
}

func (s *LegalService) currentVersion(docType legal.DocumentType) (string, bool) {
	for _, ref := range s.Current() {
		if ref.Type == docType {
			return ref.Version, true
		}
	}
	return "", false
}

// Document returns a document and its versions so far. An empty version means
// the current one; one not yet in effect is not found.
func (s *LegalService) Document(docType legal.DocumentType, version, language string) (*legal.Document, []string, error) {
	if s == nil {
		return nil, nil, ErrLegalDocumentNotFound
	}
	versions := s.library.Versions(docType, s.now())
	if version == "" && len(versions) > 0 {
		version = versions[len(versions)-1]
	}
	if !slices.Contains(versions, version) {
		return nil, nil, ErrLegalDocumentNotFound
	}
	doc, err := s.library.Document(legal.Ref{Type: docType, Version: version}, language)
	return doc, versions, err
}

// LegalChanges is the comparison of two versions of a document.
type LegalChanges struct {
	From, To, Language string
	Changes            []legal.Change
}

// Changes compares two versions of a document. An empty to means the current
// version; one not yet in effect is not found.
func (s *LegalService) Changes(docType legal.DocumentType, from, to, language string) (*LegalChanges, error) {
	if s == nil {
		return nil, ErrLegalDocumentNotFound
	}
	versions := s.library.Versions(docType, s.now())
	if to == "" && len(versions) > 0 {
		to = versions[len(versions)-1]
	}
	if !slices.Contains(versions, from) || !slices.Contains(versions, to) {
		return nil, ErrLegalDocumentNotFound
	}
	changes, compared, err := s.library.Changes(docType, from, to, language)
	if err != nil {
		return nil, err
	}
	return &LegalChanges{From: from, To: to, Language: compared, Changes: changes}, nil
}

// CoversCurrent reports whether refs name the current version of every
// published document.
func (s *LegalService) CoversCurrent(refs []legal.Ref) bool {
	for _, ref := range s.Current() {
		if !slices.Contains(refs, ref) {
			return false
		}
	}
	return true
}

// Accept records the user's acceptance of the given versions, each of which
// must be current.
func (s *LegalService) Accept(ctx context.Context, userID uuid.UUID, refs []legal.Ref) error {
	if len(refs) == 0 || s == nil {
		return nil
	}
	acceptances := make([]repository.LegalAcceptance, 0, len(refs))
	for _, ref := range refs {
		if version, ok := s.currentVersion(ref.Type); !ok || version != ref.Version {
			return ErrLegalVersionOutdated
		}
		acceptances = append(acceptances, repository.LegalAcceptance{Document: string(ref.Type), Version: ref.Version})
	}
	return s.repo.Accept(ctx, userID, acceptances)
}

// Status returns the user's position on every current document, and whether an
// acceptance is missing.
func (s *LegalService) Status(ctx context.Context, userID uuid.UUID) ([]LegalDocumentStatus, bool, error) {
	current := s.Current()
	if len(current) == 0 {
		return nil, false, nil
	}
	accepted, err := s.repo.ListByUser(ctx, userID)
	if err != nil {
		return nil, false, err
	}
	statuses := make([]LegalDocumentStatus, 0, len(current))
	required := false
	for _, ref := range current {
		status := LegalDocumentStatus{Ref: ref}
		for _, a := range accepted {
			if a.Document != string(ref.Type) {
				continue
			}
			if a.Version == ref.Version {
				at := a.AcceptedAt
				status.AcceptedAt = &at
			} else if a.Version > status.PreviousVersion {
				status.PreviousVersion = a.Version
			}
		}
		if status.AcceptedAt != nil {
			status.PreviousVersion = ""
		} else {
			required = true
		}
		statuses = append(statuses, status)
	}
	return statuses, required, nil
}

// AcceptanceRequired reports whether the user still has to accept a current
// document. A complete acceptance is remembered in memory.
func (s *LegalService) AcceptanceRequired(ctx context.Context, userID uuid.UUID) (bool, error) {
	current := s.Current()
	if len(current) == 0 {
		return false, nil
	}
	if known, ok := s.upToDate.Load(userID); ok && slices.Equal(known.([]legal.Ref), current) {
		return false, nil
	}
	_, required, err := s.Status(ctx, userID)
	if err != nil {
		return false, err
	}
	if !required {
		s.upToDate.Store(userID, current)
	}
	return required, nil
}

// CountPending counts the accounts that have not accepted every current
// document.
func (s *LegalService) CountPending(ctx context.Context) (int, error) {
	current := s.Current()
	if len(current) == 0 {
		return 0, nil
	}
	required := make([]repository.LegalAcceptance, 0, len(current))
	for _, ref := range current {
		required = append(required, repository.LegalAcceptance{Document: string(ref.Type), Version: ref.Version})
	}
	return s.repo.CountUsersMissing(ctx, required)
}
