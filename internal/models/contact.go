package models

import (
	"time"

	"github.com/google/uuid"
)

// CrewRole represents a person's role on a flight
type CrewRole string

const (
	CrewRolePIC         CrewRole = "PIC"
	CrewRoleSIC         CrewRole = "SIC"
	CrewRoleInstructor  CrewRole = "Instructor"
	CrewRoleStudent     CrewRole = "Student"
	CrewRolePassenger   CrewRole = "Passenger"
	CrewRoleSafetyPilot CrewRole = "SafetyPilot"
	CrewRoleExaminer    CrewRole = "Examiner"
)

// ValidCrewRoles returns all valid crew roles
func ValidCrewRoles() []CrewRole {
	return []CrewRole{
		CrewRolePIC, CrewRoleSIC, CrewRoleInstructor, CrewRoleStudent,
		CrewRolePassenger, CrewRoleSafetyPilot, CrewRoleExaminer,
	}
}

// IsValidCrewRole checks if a crew role is valid
func IsValidCrewRole(role CrewRole) bool {
	for _, r := range ValidCrewRoles() {
		if r == role {
			return true
		}
	}
	return false
}

// Contact represents a reusable person that a user can reference across flights
type Contact struct {
	ID        uuid.UUID `json:"id"`
	UserID    uuid.UUID `json:"userId"`
	Name      string    `json:"name"`
	Email     *string   `json:"email,omitempty"`
	Phone     *string   `json:"phone,omitempty"`
	Notes     *string   `json:"notes,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// ContactMergeOptions controls a contact merge.
type ContactMergeOptions struct {
	// RewriteInstructorNames also rewrites matching free-text instructor names.
	RewriteInstructorNames bool
	// DryRun computes the result without storing it.
	DryRun bool
}

// ContactMergeResult is the merged contact and what the merge changed.
type ContactMergeResult struct {
	Contact                *Contact `json:"contact"`
	ContactsMerged         int      `json:"contactsMerged"`
	CrewEntriesUpdated     int      `json:"crewEntriesUpdated"`
	PICNamesUpdated        int      `json:"picNamesUpdated"`
	InstructorNamesUpdated int      `json:"instructorNamesUpdated"`
	FlightsUpdated         int      `json:"flightsUpdated"`
	SignedFlightsSkipped   int      `json:"signedFlightsSkipped"`
	DryRun                 bool     `json:"dryRun"`
}

// ContactMatchReason is why two contacts look like the same person.
type ContactMatchReason string

const (
	ContactMatchSameName        ContactMatchReason = "same_name"
	ContactMatchInitial         ContactMatchReason = "initial"
	ContactMatchPartialName     ContactMatchReason = "partial_name"
	ContactMatchSimilarSpelling ContactMatchReason = "similar_spelling"
)

// ContactMergeSuggestion is a pair of contacts that may be the same person.
type ContactMergeSuggestion struct {
	// Target is the contact with the fuller name.
	Target *Contact           `json:"target"`
	Source *Contact           `json:"source"`
	Reason ContactMatchReason `json:"reason"`
}

// FlightCrewMember represents a person on board a specific flight
type FlightCrewMember struct {
	ID        uuid.UUID  `json:"id"`
	FlightID  uuid.UUID  `json:"flightId"`
	ContactID *uuid.UUID `json:"contactId,omitempty"`
	Name      string     `json:"name"`
	Role      CrewRole   `json:"role"`
}
