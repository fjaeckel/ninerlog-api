package currency

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/fjaeckel/ninerlog-api/internal/models"
	"github.com/google/uuid"
)

type fakePrivileges struct {
	list []*models.LicencePrivilege
	err  error
}

func (f fakePrivileges) ListByUser(context.Context, uuid.UUID) ([]*models.LicencePrivilege, error) {
	return f.list, f.err
}

func TestService_ULPassengerAuthorisation(t *testing.T) {
	yesterday := time.Now().AddDate(0, 0, -1)
	tomorrow := time.Now().AddDate(0, 0, 1)
	auth := func(lic uuid.UUID, expires *time.Time) []*models.LicencePrivilege {
		return []*models.LicencePrivilege{{LicenseID: lic, Kind: models.PrivilegeULPassengerAuth, ExpiresOn: expires}}
	}
	none := func(uuid.UUID) PrivilegeLister { return fakePrivileges{} }
	tests := []struct {
		name       string
		source     func(lic uuid.UUID) PrivilegeLister
		landings   int
		wantStatus Status
		wantKey    string
	}{
		{"recorded", func(l uuid.UUID) PrivilegeLister { return fakePrivileges{list: auth(l, nil)} }, 3, StatusCurrent, MsgPaxCurrentDayNoNight},
		{"recorded and unexpired", func(l uuid.UUID) PrivilegeLister { return fakePrivileges{list: auth(l, &tomorrow)} }, 3, StatusCurrent, MsgPaxCurrentDayNoNight},
		{"none recorded", none, 3, StatusUnknown, MsgPaxULAuthorisationMissing},
		{"expired", func(l uuid.UUID) PrivilegeLister { return fakePrivileges{list: auth(l, &yesterday)} }, 3, StatusUnknown, MsgPaxULAuthorisationMissing},
		{"on another licence", func(uuid.UUID) PrivilegeLister { return fakePrivileges{list: auth(uuid.New(), nil)} }, 3, StatusUnknown, MsgPaxULAuthorisationMissing},
		{"none recorded, landings short", none, 2, StatusExpired, MsgPaxNotCurrent},
		{"recorded, landings short", func(l uuid.UUID) PrivilegeLister { return fakePrivileges{list: auth(l, nil)} }, 2, StatusExpired, MsgPaxNotCurrent},
		{"read failed", func(uuid.UUID) PrivilegeLister { return fakePrivileges{err: errors.New("down")} }, 3, StatusCurrent, MsgPaxCurrentPrivilegeSeparat},
		{"no source", func(uuid.UUID) PrivilegeLister { return nil }, 3, StatusCurrent, MsgPaxCurrentPrivilegeSeparat},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			licRepo, crRepo, dp := newMockLicenseRepo(), newMockCRRepo(), newMockFlightDataProvider()
			userID := uuid.New()
			lic := &models.License{ID: uuid.New(), UserID: userID, RegulatoryAuthority: "DULV", LicenseType: "UL"}
			licRepo.licenses[lic.ID] = lic
			kind := models.ULKindThreeAxis
			crRepo.ratings[lic.ID] = []*models.ClassRating{{ID: uuid.New(), LicenseID: lic.ID, ClassType: models.ClassTypeUL, ULKind: &kind}}
			dp.progressByClass[models.ClassTypeUL] = &Progress{Landings: tc.landings, DayLandings: tc.landings}
			svc := newULService(licRepo, crRepo, dp)
			if src := tc.source(lic.ID); src != nil {
				svc.SetPrivilegeSource(src)
			}
			got, err := svc.EvaluateAll(context.Background(), userID)
			if err != nil || len(got.PassengerCurrency) != 1 {
				t.Fatalf("EvaluateAll() = %+v, %v", got, err)
			}
			pax := got.PassengerCurrency[0]
			if pax.DayStatus != tc.wantStatus || pax.MessageKey != tc.wantKey {
				t.Errorf("got %s %s, want %s %s", pax.DayStatus, pax.MessageKey, tc.wantStatus, tc.wantKey)
			}
			if pax.DayLandings != tc.landings {
				t.Errorf("dayLandings = %d, want %d", pax.DayLandings, tc.landings)
			}
		})
	}
}
