package service

import (
	"context"
	"errors"
	"time"

	"github.com/fjaeckel/ninerlog-api/internal/models"
	"github.com/fjaeckel/ninerlog-api/internal/repository"
	"github.com/google/uuid"
)

var (
	ErrCredentialNotFound     = errors.New("credential not found")
	ErrUnauthorizedCredential = errors.New("unauthorized access to credential")
	ErrExpiryBeforeIssue      = errors.New("expiry date must be after issue date")
)

type CredentialService struct {
	credentialRepo repository.CredentialRepository
}

func NewCredentialService(credentialRepo repository.CredentialRepository) *CredentialService {
	return &CredentialService{credentialRepo: credentialRepo}
}

func (s *CredentialService) CreateCredential(ctx context.Context, credential *models.Credential) error {
	if err := models.ValidateCredentialTextFields(credential); err != nil {
		return err
	}
	if credential.ExpiryDate != nil && credential.ExpiryDate.Before(credential.IssueDate) {
		return ErrExpiryBeforeIssue
	}
	return s.credentialRepo.Create(ctx, credential)
}

func (s *CredentialService) GetCredential(ctx context.Context, id, userID uuid.UUID) (*models.Credential, error) {
	credential, err := s.credentialRepo.GetByID(ctx, id)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return nil, ErrCredentialNotFound
		}
		return nil, err
	}
	if credential.UserID != userID {
		return nil, ErrUnauthorizedCredential
	}
	return credential, nil
}

func (s *CredentialService) ListCredentials(ctx context.Context, userID uuid.UUID) ([]*models.Credential, error) {
	return s.credentialRepo.GetByUserID(ctx, userID, nil)
}

// ListCredentialsUpdatedSince returns the user's credentials that changed
// strictly after the given instant, for delta-syncing clients.
func (s *CredentialService) ListCredentialsUpdatedSince(ctx context.Context, userID uuid.UUID, updatedSince time.Time) ([]*models.Credential, error) {
	return s.credentialRepo.GetByUserID(ctx, userID, &updatedSince)
}

func (s *CredentialService) UpdateCredential(ctx context.Context, credential *models.Credential, userID uuid.UUID) error {
	if _, err := s.GetCredential(ctx, credential.ID, userID); err != nil {
		return err
	}
	if err := models.ValidateCredentialTextFields(credential); err != nil {
		return err
	}
	if credential.ExpiryDate != nil && credential.ExpiryDate.Before(credential.IssueDate) {
		return ErrExpiryBeforeIssue
	}
	return s.credentialRepo.Update(ctx, credential)
}

func (s *CredentialService) DeleteCredential(ctx context.Context, id, userID uuid.UUID) error {
	if _, err := s.GetCredential(ctx, id, userID); err != nil {
		return err
	}
	return s.credentialRepo.Delete(ctx, id)
}
