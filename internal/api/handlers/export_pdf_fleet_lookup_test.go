package handlers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/fjaeckel/ninerlog-api/internal/api/generated"
	"github.com/fjaeckel/ninerlog-api/internal/models"
	"github.com/fjaeckel/ninerlog-api/internal/service"
	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"
)

// countingAircraftRepo counts GetByUserID calls.
type countingAircraftRepo struct {
	*mockAircraftRepo
	listCalls int
}

func (r *countingAircraftRepo) GetByUserID(ctx context.Context, userID uuid.UUID, updatedSince *time.Time) ([]*models.Aircraft, error) {
	r.listCalls++
	return r.mockAircraftRepo.GetByUserID(ctx, userID, updatedSince)
}

// fixedClassRatingRepo returns the same class ratings for every licence.
type fixedClassRatingRepo struct {
	service.ClassRatingRepository
	ratings []*models.ClassRating
}

func (r *fixedClassRatingRepo) GetByLicenseID(context.Context, uuid.UUID) ([]*models.ClassRating, error) {
	return r.ratings, nil
}

func seedFleetLookupHandler(t *testing.T) (*APIHandler, uuid.UUID, *countingAircraftRepo, openapi_types.UUID) {
	t.Helper()
	h, userID := seedPDFExportHandler(t, 10)

	repo := &countingAircraftRepo{mockAircraftRepo: newMockAircraftRepo()}
	sep := string(models.ClassTypeSEPLand)
	mep := string(models.ClassTypeMEPLand)
	for reg, class := range map[string]*string{"D-EABC": &sep, "D-EFGH": &mep} {
		id := uuid.New()
		repo.aircraft[id] = &models.Aircraft{ID: id, UserID: userID, Registration: reg, AircraftClass: class}
	}
	h.aircraftService = service.NewAircraftService(repo)

	licenseID := uuid.New()
	h.classRatingService = service.NewClassRatingService(
		&fixedClassRatingRepo{ratings: []*models.ClassRating{{LicenseID: licenseID, ClassType: models.ClassTypeSEPLand}}},
		&singleLicenseRepo{license: &models.License{ID: licenseID, UserID: userID}},
	)
	return h, userID, repo, openapi_types.UUID(licenseID)
}

func TestExportFlightsPDF_ListsFleetOnce(t *testing.T) {
	easa := generated.ExportFlightsPDFParamsFormatEasa
	faa := generated.ExportFlightsPDFParamsFormatFaa
	tests := []struct {
		name       string
		format     *generated.ExportFlightsPDFParamsFormat
		withLic    bool
		wantListed int
	}{
		{"easa with licence filter", &easa, true, 1},
		{"default format with licence filter", nil, true, 1},
		{"easa without licence filter", &easa, false, 1},
		{"faa with licence filter", &faa, true, 1},
		{"faa without licence filter", &faa, false, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h, userID, repo, licenseID := seedFleetLookupHandler(t)
			params := generated.ExportFlightsPDFParams{Format: tt.format}
			if tt.withLic {
				params.LogbookLicenseId = &licenseID
			}

			w := httptest.NewRecorder()
			c := authenticatedContext(w, userID)
			c.Request = httptest.NewRequest("GET", "/exports/pdf", nil)
			h.ExportFlightsPDF(c, params)

			if w.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200: %s", w.Code, w.Body.String())
			}
			if repo.listCalls != tt.wantListed {
				t.Errorf("ListAircraft calls = %d, want %d", repo.listCalls, tt.wantListed)
			}
		})
	}
}

func TestFilterToLicenceClasses_UsesSuppliedFleet(t *testing.T) {
	h, userID, repo, licenseID := seedFleetLookupHandler(t)
	flights := buildSamplePDFFlights(10)

	calls := 0
	fleet := func() fleetClasses {
		calls++
		return h.fleetClassLookup(context.Background(), userID)
	}
	got, filtered := h.filterToLicenceClasses(context.Background(), userID, &licenseID, flights, fleet)

	if !filtered {
		t.Fatal("expected the licence filter to apply")
	}
	if calls != 1 || repo.listCalls != 1 {
		t.Errorf("fleet calls = %d, ListAircraft calls = %d, want 1 and 1", calls, repo.listCalls)
	}
	if len(got) != 2 {
		t.Fatalf("kept %d flights, want 2", len(got))
	}
	for _, f := range got {
		if f.AircraftReg != "D-EABC" {
			t.Errorf("kept flight in %s, want only D-EABC", f.AircraftReg)
		}
	}
}
