package currency

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/fjaeckel/ninerlog-api/internal/models"
	"github.com/google/uuid"
)

// profCheckErrProvider fails GetLastProficiencyCheck with err when set.
type profCheckErrProvider struct {
	*mockFlightDataProvider
	err   error
	calls int
}

func (p *profCheckErrProvider) GetLastProficiencyCheck(ctx context.Context, userID uuid.UUID, classTypes []models.ClassType, since time.Time) (*time.Time, error) {
	p.calls++
	if p.err != nil {
		return nil, p.err
	}
	return p.mockFlightDataProvider.GetLastProficiencyCheck(ctx, userID, classTypes, since)
}

type easaProfCheckCase struct {
	name        string
	licenseType string
	class       models.ClassType
	expiry      *time.Time
	ruleKey     string
	// seed sets experience that does not meet the rule on its own.
	seed func(dp *mockFlightDataProvider)
}

func easaProfCheckCases() []easaProfCheckCase {
	return []easaProfCheckCase{
		{"MEP/SET FCL.740.A(b)(2)", "CPL", models.ClassTypeMEPLand, futureDate(6), easaMEPSETRule.displayKey,
			func(dp *mockFlightDataProvider) {
				dp.progressByClass[models.ClassTypeMEPLand] = &Progress{Flights: 3}
			}},
		{"IR FCL.625.A", "PPL", models.ClassTypeIR, futureDate(6), easaIRRule.displayKey,
			func(dp *mockFlightDataProvider) { dp.progressAll = &Progress{IFRMinutes: 900} }},
		{"LAPL(A) FCL.140.A", "LAPL", models.ClassTypeSEPLand, nil, easaLAPLRule.displayKey,
			func(dp *mockFlightDataProvider) {
				dp.progressByClass[models.ClassTypeSEPLand] = &Progress{TotalMinutes: 300, Landings: 4}
			}},
		{"SPL SFCL.160(a)", "SPL", models.ClassTypeGlider, nil, easaSPLRule.displayKey,
			func(dp *mockFlightDataProvider) {
				dp.progressByClass[models.ClassTypeGlider] = &Progress{PICMinutes: 120, Launches: 6}
			}},
		{"SPL TMG SFCL.160(b)", "SPL", models.ClassTypeTMG, nil, easaSPLTMGRule.displayKey,
			func(dp *mockFlightDataProvider) {
				dp.progressByClass[models.ClassTypeTMG] = &Progress{PICMinutes: 200, Landings: 5}
			}},
	}
}

func evaluateEASAProfCheckCase(tc easaProfCheckCase, dp *profCheckErrProvider) ClassRatingCurrency {
	rating := &models.ClassRating{ID: uuid.New(), ClassType: tc.class, ExpiryDate: tc.expiry, LicenseID: uuid.New()}
	license := &models.License{ID: rating.LicenseID, UserID: uuid.New(), RegulatoryAuthority: "EASA", LicenseType: tc.licenseType}
	return NewEASAEvaluator().Evaluate(context.Background(), rating, license, dp)
}

func TestEASA_ProficiencyCheckReadError_IsEvaluationFailed(t *testing.T) {
	for _, tc := range easaProfCheckCases() {
		t.Run(tc.name, func(t *testing.T) {
			mock := newMockFlightDataProvider()
			tc.seed(mock)
			dp := &profCheckErrProvider{mockFlightDataProvider: mock, err: context.DeadlineExceeded}

			res := evaluateEASAProfCheckCase(tc, dp)

			if res.RuleDescriptionKey != tc.ruleKey {
				t.Fatalf("rule = %q, want %q", res.RuleDescriptionKey, tc.ruleKey)
			}
			if dp.calls == 0 {
				t.Fatal("GetLastProficiencyCheck was not called")
			}
			if res.Status != StatusUnknown || res.MessageKey != MsgRatingEvaluationFailed {
				t.Errorf("status = %s / %s, want %s / %s", res.Status, res.MessageKey, StatusUnknown, MsgRatingEvaluationFailed)
			}
			if findReq(res.Requirements, ReqKeyProficiencyCheck) != nil {
				t.Errorf("proficiency check requirement reported despite read error: %+v", res.Requirements)
			}
		})
	}
}

func TestEASA_ProficiencyCheckReadError_ExperienceMetStillFails(t *testing.T) {
	mock := newMockFlightDataProvider()
	mock.progressByClass[models.ClassTypeMEPLand] = &Progress{Flights: 10, InstructorMinutes: 60}
	dp := &profCheckErrProvider{mockFlightDataProvider: mock, err: errors.New("db down")}

	res := evaluateEASAProfCheckCase(easaProfCheckCases()[0], dp)

	if res.Status != StatusUnknown || res.MessageKey != MsgRatingEvaluationFailed {
		t.Errorf("status = %s / %s, want %s / %s", res.Status, res.MessageKey, StatusUnknown, MsgRatingEvaluationFailed)
	}
}

func TestEASA_ProficiencyCheckRead_StatusesUnchanged(t *testing.T) {
	checkDate := time.Now().AddDate(0, -2, 0)
	for _, tc := range easaProfCheckCases() {
		t.Run(tc.name+" without check", func(t *testing.T) {
			mock := newMockFlightDataProvider()
			tc.seed(mock)
			res := evaluateEASAProfCheckCase(tc, &profCheckErrProvider{mockFlightDataProvider: mock})

			if res.Status != StatusExpiring {
				t.Errorf("status = %s (%s), want %s", res.Status, res.MessageKey, StatusExpiring)
			}
			if r := findReq(res.Requirements, ReqKeyProficiencyCheck); r == nil || r.Met {
				t.Errorf("proficiency check requirement = %+v, want unmet", r)
			}
		})
		t.Run(tc.name+" with check", func(t *testing.T) {
			mock := newMockFlightDataProvider()
			tc.seed(mock)
			mock.lastProficiencyCheck = &checkDate
			res := evaluateEASAProfCheckCase(tc, &profCheckErrProvider{mockFlightDataProvider: mock})

			if res.Status != StatusCurrent {
				t.Errorf("status = %s (%s), want %s", res.Status, res.MessageKey, StatusCurrent)
			}
			if r := findReq(res.Requirements, ReqKeyProficiencyCheck); r == nil || !r.Met {
				t.Errorf("proficiency check requirement = %+v, want met", r)
			}
		})
	}
}
