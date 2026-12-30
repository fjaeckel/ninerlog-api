package legal

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeDocs(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, body := range files {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func day(s string) time.Time {
	d, _ := time.Parse(time.DateOnly, s)
	return d
}

func TestLibrary_VersionsAndLanguages(t *testing.T) {
	lib, err := Load(writeDocs(t, map[string]string{
		"privacy/2027-01-01.en.md": "# Privacy\n\nOld.",
		"privacy/2027-01-01.de.md": "# Datenschutz\n\nAlt.",
		"privacy/2027-03-01.en.md": "# Privacy\n\nNew.",
		"terms/2027-02-01.de.md":   "# Bedingungen\n\nText.",
		"terms/notes.txt":          "ignored",
	}))
	if err != nil {
		t.Fatal(err)
	}

	if got := lib.Current(day("2026-12-31")); len(got) != 0 {
		t.Errorf("before the first version: %v, want none", got)
	}
	if got := lib.Current(day("2027-02-28")); len(got) != 2 || got[0] != (Ref{Terms, "2027-02-01"}) || got[1] != (Ref{Privacy, "2027-01-01"}) {
		t.Errorf("Current = %v", got)
	}
	if got := lib.Current(day("2027-03-01")); got[1].Version != "2027-03-01" {
		t.Errorf("a version takes effect on its own date, got %v", got)
	}

	for _, tc := range []struct {
		ref               Ref
		lang, want, title string
	}{
		{Ref{Privacy, "2027-01-01"}, "de", "de", "Datenschutz"},
		{Ref{Privacy, "2027-03-01"}, "de", "en", "Privacy"},
		{Ref{Terms, "2027-02-01"}, "en", "de", "Bedingungen"},
	} {
		doc, err := lib.Document(tc.ref, tc.lang)
		if err != nil || doc.Language != tc.want || doc.Title != tc.title {
			t.Errorf("Document(%v, %s) = %+v, %v", tc.ref, tc.lang, doc, err)
		}
	}
	if _, err := lib.Document(Ref{Terms, "2020-01-01"}, "en"); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown version: %v, want ErrNotFound", err)
	}
	if _, lang, err := lib.Changes(Privacy, "2027-01-01", "2027-03-01", "de"); err != nil || lang != "en" {
		t.Errorf("Changes without a shared German text = %q, %v, want en", lang, err)
	}
	if _, _, err := lib.Changes(Terms, "2020-01-01", "2027-02-01", "en"); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown from: %v, want ErrNotFound", err)
	}
}

func TestLoad_RejectsMisnamedAndEmptyFiles(t *testing.T) {
	for name, body := range map[string]string{
		"terms/terms.md":         "x",
		"terms/2027-13-01.en.md": "x",
		"terms/2027-01-01.md":    "x",
		"terms/2027-01-01.en.md": " \n",
	} {
		if _, err := Load(writeDocs(t, map[string]string{name: body})); err == nil {
			t.Errorf("%s with %q loaded, want an error", name, body)
		}
	}
	if _, err := Load(filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Error("a missing folder loaded, want an error")
	}
}

func render(c Change) string {
	var b strings.Builder
	b.WriteString(string(c.Kind) + "@" + c.Section + ":")
	for _, s := range c.Segments {
		switch s.Kind {
		case Added:
			b.WriteString("{+" + s.Text + "+}")
		case Removed:
			b.WriteString("{-" + s.Text + "-}")
		default:
			b.WriteString(s.Text)
		}
	}
	return b.String()
}

func TestDiff(t *testing.T) {
	older := "# Privacy\n\n## Logs\n\nServer logs are kept for\n14 days.\n\n- Name\n- Email\n\n## Contact\n\nWrite to [us](mailto:a@example.com).\n"
	newer := "# Privacy\n\n## Logs\n\nServer logs are kept for 24 hours.\n\n- Name\n- Email\n- Home airport\n\n## Contact\n\nWrite to [us](mailto:b@example.com).\n\n| Data | Time |\n|---|---|\n| Mail | 1 day |\n"
	want := []string{
		"changed@Logs:Server logs are kept for{- 14 days.-}{+ 24 hours.+}",
		"added@Logs:{+Home airport+}",
		"changed@Contact:Write to us{- (a@example.com).-}{+ (b@example.com).+}",
		"added@Contact:{+Data – Time+}",
		"added@Contact:{+Mail – 1 day+}",
	}
	got := Diff(older, newer)
	if len(got) != len(want) {
		t.Fatalf("got %d changes, want %d: %+v", len(got), len(want), got)
	}
	for i := range want {
		if r := render(got[i]); r != want[i] {
			t.Errorf("change %d = %q, want %q", i, r, want[i])
		}
	}
}

func TestDiff_IdenticalAndRemoved(t *testing.T) {
	text := "# T\n\nOne sentence.\n\nAnother one here.\n"
	if got := Diff(text, text); len(got) != 0 {
		t.Errorf("identical texts: %+v", got)
	}
	// Re-wrapping and emphasis are not changes.
	if got := Diff("Some **bold** text\nover lines", "Some bold text over\nlines"); len(got) != 0 {
		t.Errorf("layout-only difference: %+v", got)
	}
	got := Diff(text, "# T\n\nAnother one here.\n")
	if len(got) != 1 || render(got[0]) != "removed@T:{-One sentence.-}" {
		t.Errorf("removed block: %+v", got)
	}
}

func TestDiff_NumberAtLineStart(t *testing.T) {
	got := Diff("Valid until\n31. December 2027 for all.\n", "Valid until\n30. December 2027 for all.\n")
	if len(got) != 1 || render(got[0]) != "changed@:Valid until{- 31.-}{+ 30.+} December 2027 for all." {
		t.Errorf("wrapped date: %+v", got)
	}
	if got := Diff("Valid until 31. December 2027.", "Valid until\n31. December 2027."); len(got) != 0 {
		t.Errorf("re-wrapped date: %+v", got)
	}
	if got := Diff("31. December applies.\n", "30. December applies.\n"); len(got) != 1 {
		t.Errorf("block starting with a date: %+v", got)
	}
	got = Diff("1. one\n2. three\n", "1. one\n2. two\n3. three\n")
	if len(got) != 1 || render(got[0]) != "added@:{+two+}" {
		t.Errorf("inserted item: %+v", got)
	}
}

func TestLibrary_ChangesInAnySharedLanguage(t *testing.T) {
	lib := &Library{texts: map[DocumentType]map[string]map[string]string{Terms: {
		"2026-01-01": {"de": "# AGB\n\nAlt."},
		"2026-02-01": {"de": "# AGB\n\nNeu.", "en": "# Terms\n\nNew."},
	}}}
	changes, language, err := lib.Changes(Terms, "2026-01-01", "2026-02-01", "en")
	if err != nil || language != "de" || len(changes) != 2 {
		t.Errorf("changes = %+v, %q, %v", changes, language, err)
	}
}
