package models

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
)

// LicencePrivilegeKind is the kind of a privilege recorded on a licence.
type LicencePrivilegeKind string

// PrivilegeULPassengerAuth is the German UL passenger authorisation (LuftPersV §84a).
const PrivilegeULPassengerAuth LicencePrivilegeKind = "UL_PASSENGER_AUTH" // #nosec G101

// Bounds on licence privilege fields.
const (
	LicencePrivilegeDetailMaxLen = 100
	LicencePrivilegeNotesMaxLen  = 1000
)

// ErrInvalidLicencePrivilege is returned when a privilege fails validation.
var ErrInvalidLicencePrivilege = errors.New("invalid licence privilege")

// ValidLicencePrivilegeKinds returns every privilege kind.
func ValidLicencePrivilegeKinds() []LicencePrivilegeKind {
	return []LicencePrivilegeKind{PrivilegeULPassengerAuth}
}

// IsValid reports whether k is a known privilege kind.
func (k LicencePrivilegeKind) IsValid() bool {
	for _, v := range ValidLicencePrivilegeKinds() {
		if v == k {
			return true
		}
	}
	return false
}

// LicencePrivilege is a rating, endorsement or authorisation recorded on a
// licence.
type LicencePrivilege struct {
	ID        uuid.UUID            `json:"id"`
	UserID    uuid.UUID            `json:"userId"`
	LicenseID uuid.UUID            `json:"licenseId"`
	Kind      LicencePrivilegeKind `json:"kind"`
	Detail    *string              `json:"detail,omitempty"`
	IssuedOn  *time.Time           `json:"issuedOn,omitempty"`
	ExpiresOn *time.Time           `json:"expiresOn,omitempty"`
	Notes     *string              `json:"notes,omitempty"`
	CreatedAt time.Time            `json:"createdAt"`
	UpdatedAt time.Time            `json:"updatedAt"`
}

// Validate checks the kind, the dates and text lengths. It trims detail (blank
// becomes nil) and truncates dates to the day.
func (p *LicencePrivilege) Validate() error {
	if !p.Kind.IsValid() {
		return fmt.Errorf("%w: unknown kind %q", ErrInvalidLicencePrivilege, p.Kind)
	}
	if p.Detail != nil {
		d := strings.TrimSpace(*p.Detail)
		p.Detail = &d
		if d == "" {
			p.Detail = nil
		}
	}
	if err := ValidateOptionalStringLength("detail", p.Detail, LicencePrivilegeDetailMaxLen); err != nil {
		return err
	}
	if err := ValidateOptionalStringLength("notes", p.Notes, LicencePrivilegeNotesMaxLen); err != nil {
		return err
	}
	p.IssuedOn = dateOnlyPtr(p.IssuedOn)
	p.ExpiresOn = dateOnlyPtr(p.ExpiresOn)
	if p.IssuedOn != nil && p.ExpiresOn != nil && p.ExpiresOn.Before(*p.IssuedOn) {
		return fmt.Errorf("%w: expiresOn must not be before issuedOn", ErrInvalidLicencePrivilege)
	}
	return nil
}

// IsExpiredOn reports whether the privilege has an expiry date before day.
func (p *LicencePrivilege) IsExpiredOn(day time.Time) bool {
	return ExpiredAt(p.ExpiresOn, day)
}

func dateOnlyPtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	d := expiryDate(*t)
	return &d
}
