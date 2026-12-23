package service

import (
	"fmt"
	"testing"
	"time"

	"github.com/fjaeckel/ninerlog-api/internal/models"
	"github.com/fjaeckel/ninerlog-api/internal/repository"
	"github.com/google/uuid"
)

func people(names ...string) []*models.Contact {
	out := make([]*models.Contact, len(names))
	for i, n := range names {
		out[i] = &models.Contact{ID: uuid.New(), Name: n}
	}
	return out
}

func TestSuggestMerges_Names(t *testing.T) {
	tests := []struct {
		a, b   string
		target string
		reason models.ContactMatchReason
	}{
		{"Müller, Hans", "Hans Mueller", "Hans Mueller", models.ContactMatchSameName},
		{"Dr. Hans Meier", "hans  meier", "Dr. Hans Meier", models.ContactMatchSameName},
		{"José Peña", "Jose Pena", "José Peña", models.ContactMatchSameName},
		{"H. Meier", "Hans Meier", "Hans Meier", models.ContactMatchInitial},
		{"Meier H", "Hans Meier", "Hans Meier", models.ContactMatchInitial},
		{"Meier", "Hans Meier", "Hans Meier", models.ContactMatchPartialName},
		{"Hans", "Hans Meier", "Hans Meier", models.ContactMatchPartialName},
		{"Hans Meier", "Hans Peter Meier", "Hans Peter Meier", models.ContactMatchPartialName},
		{"Hnas Müller", "Hans Müller", "Hnas Müller", models.ContactMatchSimilarSpelling},
		{"Hans Muller", "Hans Müller", "Hans Muller", models.ContactMatchSimilarSpelling},
		{"Hans Meier", "Hans Meyer", "Hans Meier", models.ContactMatchSimilarSpelling},
		{"Hans Meier", "Eva Meier", "", ""},
		{"H. Meier", "Eva Meier", "", ""},
		{"Hans Meier", "Hans Schulz", "", ""},
		{"Jan Meier", "Jon Meier", "", ""},
		{"Meier", "Meyer", "", ""},
		{"H. Meier", "H. Schulz", "", ""},
		{"...", "Dr.", "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.a+" and "+tt.b, func(t *testing.T) {
			got := suggestMerges(people(tt.a, tt.b), nil)
			if tt.reason == "" {
				if len(got) != 0 {
					t.Fatalf("suggested %s, want nothing", got[0].Reason)
				}
				return
			}
			if len(got) != 1 {
				t.Fatalf("suggestions = %d, want 1", len(got))
			}
			if got[0].Reason != tt.reason || got[0].Target.Name != tt.target {
				t.Errorf("got %s into %q, want %s into %q", got[0].Reason, got[0].Target.Name, tt.reason, tt.target)
			}
		})
	}
}

func TestSuggestMerges_SkipsPeopleOnTheSameFlight(t *testing.T) {
	c := people("Meier", "Hans Meier", "Eva Meier")
	apart := map[repository.ContactPair]bool{repository.NewContactPair(c[1].ID, c[0].ID): true}
	got := suggestMerges(c, apart)
	if len(got) != 1 || got[0].Target != c[2] || got[0].Source != c[0] {
		t.Errorf("suggestions = %+v, want only Meier into Eva Meier", got)
	}
}

func TestSuggestMerges_RanksAndCaps(t *testing.T) {
	names := []string{"Hans Meyer", "Hans Meier", "Meier, Hans"}
	for i := range maxMergeSuggestions + 10 {
		names = append(names, fmt.Sprintf("Pilot%d", i), fmt.Sprintf("Pilot%d Test%d", i, i))
	}
	got := suggestMerges(people(names...), nil)
	if len(got) != maxMergeSuggestions {
		t.Fatalf("suggestions = %d, want %d", len(got), maxMergeSuggestions)
	}
	if got[0].Reason != models.ContactMatchSameName || got[1].Reason != models.ContactMatchPartialName {
		t.Errorf("order = %s, %s", got[0].Reason, got[1].Reason)
	}
}

func TestSuggestMerges_BoundedOnManyAlikeNames(t *testing.T) {
	names := make([]string, 20000)
	for i := range names {
		names[i] = fmt.Sprintf("Person%d Meier", i)
	}
	start := time.Now()
	suggestMerges(people(names...), nil)
	if d := time.Since(start); d > 10*time.Second {
		t.Errorf("took %s", d)
	}
}
