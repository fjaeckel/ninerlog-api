package service

import (
	"testing"
	"time"
)

func TestFormatDateForUser(t *testing.T) {
	date := time.Date(2026, 3, 15, 0, 0, 0, 0, time.UTC)

	tests := []struct {
		format string
		want   string
	}{
		{"DD.MM.YYYY", "15.03.2026"},
		{"MM/DD/YYYY", "03/15/2026"},
		{"YYYY-MM-DD", "2026-03-15"},
		{"", "15.03.2026"},        // default
		{"unknown", "15.03.2026"}, // fallback
	}

	for _, tt := range tests {
		got := formatDateForUser(date, tt.format)
		if got != tt.want {
			t.Errorf("formatDateForUser(%q) = %q, want %q", tt.format, got, tt.want)
		}
	}
}

func TestUuidFromString(t *testing.T) {
	id1 := uuidFromString("test-string")
	id2 := uuidFromString("test-string")
	id3 := uuidFromString("different-string")

	// Same input produces same UUID
	if id1 != id2 {
		t.Error("uuidFromString should be deterministic")
	}
	// Different input produces different UUID
	if id1 == id3 {
		t.Error("uuidFromString should produce different UUIDs for different inputs")
	}
}

func strPtr(s string) *string {
	return &s
}
