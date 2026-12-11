package currency

import (
	"context"
	"log/slog"
	"time"

	"github.com/fjaeckel/ninerlog-api/internal/models"
	"github.com/google/uuid"
)

// PrivilegeLister lists a user's licence privileges across licences.
type PrivilegeLister interface {
	ListByUser(ctx context.Context, userID uuid.UUID) ([]*models.LicencePrivilege, error)
}

// SetPrivilegeSource wires the licence privileges. With none wired, results
// carry no privilege-dependent statements.
func (s *Service) SetPrivilegeSource(l PrivilegeLister) {
	s.privileges = l
}

// loadPrivileges returns the user's privileges by licence; ok is false when
// no source is wired or the read failed.
func (s *Service) loadPrivileges(ctx context.Context, userID uuid.UUID) (map[uuid.UUID][]*models.LicencePrivilege, bool) {
	if s.privileges == nil {
		return nil, false
	}
	list, err := s.privileges.ListByUser(ctx, userID)
	if err != nil {
		slog.Error("currency: list licence privileges failed", "user_id", userID, "error", err)
		return nil, false
	}
	out := make(map[uuid.UUID][]*models.LicencePrivilege, len(list))
	for _, p := range list {
		out[p.LicenseID] = append(out[p.LicenseID], p)
	}
	return out, true
}

// applyULPassengerAuthorisation applies the LuftPersV §84a passenger
// authorisation to a current German ultralight passenger currency: without an
// unexpired one it becomes unknown.
func applyULPassengerAuthorisation(pax *PassengerCurrency, privileges []*models.LicencePrivilege, now time.Time) {
	if pax.ULKind == nil || pax.DayStatus != StatusCurrent {
		return
	}
	for _, p := range privileges {
		if p.Kind == models.PrivilegeULPassengerAuth && !p.IsExpiredOn(now) {
			pax.setMsg(MsgPaxCurrentDayNoNight, nil)
			return
		}
	}
	pax.DayStatus = StatusUnknown
	pax.setMsg(MsgPaxULAuthorisationMissing, nil)
}
