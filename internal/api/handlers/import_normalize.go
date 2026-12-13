package handlers

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/fjaeckel/ninerlog-api/internal/airports"
	"github.com/fjaeckel/ninerlog-api/internal/api/generated"
)

// parseForeFlightApproach parses a single ForeFlight Approach cell into an
// ApproachEntryInput and the number of approaches recorded in that cell.
// ForeFlight encodes structured approach data inside the cell as
//
//	count;type;runway;airport;notes
//
// (the inner semicolons live inside a quoted CSV cell). Older or free-text
// cells like "ILS RWY 23" are still counted as a single approach with the
// type best-effort normalised against ApproachType. An empty cell returns
// (nil, 0).
func parseForeFlightApproach(s string) (*generated.ApproachEntryInput, int) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, 0
	}
	parts := strings.Split(s, ";")
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	// Drop trailing empties caused by the ForeFlight trailing ';'.
	for len(parts) > 0 && parts[len(parts)-1] == "" {
		parts = parts[:len(parts)-1]
	}
	if len(parts) == 0 {
		return nil, 0
	}

	// Structured form: leading numeric count + at least a type token.
	if len(parts) >= 2 {
		if n, err := strconv.Atoi(parts[0]); err == nil && n > 0 {
			entry := generated.ApproachEntryInput{
				Type: normalizeApproachType(parts[1]),
			}
			if len(parts) >= 3 && parts[2] != "" {
				rwy := parts[2]
				entry.Runway = &rwy
			}
			if len(parts) >= 4 && parts[3] != "" {
				ap := strings.ToUpper(parts[3])
				entry.Airport = &ap
			}
			return &entry, n
		}
	}

	// Free-text fallback: count as one approach, best-effort type.
	entry := generated.ApproachEntryInput{Type: normalizeApproachType(parts[0])}
	return &entry, 1
}

// normalizeApproachType maps a free-form approach-type string (as written
// by ForeFlight or a human in a CSV) to a valid generated.ApproachType.
func normalizeApproachType(s string) generated.ApproachType {
	u := strings.ToUpper(strings.TrimSpace(s))
	switch {
	case u == "":
		return generated.ApproachTypeUnknown
	case strings.HasPrefix(u, "ILS"):
		return generated.ApproachTypeILS
	case strings.HasPrefix(u, "LOC"):
		return generated.ApproachTypeLOC
	case strings.HasPrefix(u, "VOR"):
		return generated.ApproachTypeVOR
	case strings.HasPrefix(u, "NDB"):
		return generated.ApproachTypeNDB
	case strings.Contains(u, "RNAV"), strings.Contains(u, "GPS"), strings.Contains(u, "RNP"):
		return generated.ApproachTypeRNAVGPS
	case strings.HasPrefix(u, "LDA"):
		return generated.ApproachTypeLDA
	case strings.HasPrefix(u, "SDF"):
		return generated.ApproachTypeSDF
	case strings.HasPrefix(u, "PAR"):
		return generated.ApproachTypePAR
	case strings.HasPrefix(u, "ASR"):
		return generated.ApproachTypeASR
	case strings.Contains(u, "VISUAL"):
		return generated.ApproachTypeVisual
	case strings.Contains(u, "CIRCLING"):
		return generated.ApproachTypeCircling
	default:
		return generated.ApproachTypeOther
	}
}

// isSelfCrewSentinel reports whether a crew cell names the logbook's owner
// rather than another person.
//
// FLYLOG.io writes the literal string SELF into whichever NAME_* column the
// pilot occupied on that flight — NAME_STUDENT on a training flight, NAME_PIC
// when flying as commander. Taken at face value it produces a crew member and
// then a contact called "SELF", which pollutes the address book and, worse,
// links every such flight to one bogus person.
//
// Only the exact word is treated as a sentinel. "Self" appearing inside a real
// name is left alone, and no attempt is made to guess at other markers ("ME",
// initials): a wrongly dropped crew member is silent data loss, which is worse
// than one odd-looking contact.
func isSelfCrewSentinel(name string) bool {
	return strings.EqualFold(strings.TrimSpace(name), "SELF")
}

// nameSuffixes are the trailing name parts that are not given names, so
// "Fitzgerald, Jr." must not be rewritten to "Jr. Fitzgerald".
var nameSuffixes = map[string]bool{
	"jr": true, "jr.": true, "sr": true, "sr.": true,
	"ii": true, "iii": true, "iv": true,
	"phd": true, "ph.d.": true, "md": true, "m.d.": true,
}

// normalizePersonName rewrites a "Surname, First" crew name into "First
// Surname", and leaves everything else exactly as written.
//
// Vereinsflieger is the format that forces this: its Pilot column is always
// "Rivera, Alex" where every other logbook here writes "Alex Rivera".
// Contacts are deduplicated by name, so without the rewrite the same person
// arrives as two contacts — one per logbook the pilot migrated from — and the
// flights they flew together end up split between them.
//
// The conditions are deliberately narrow, because the cost of a false positive
// is a mangled name on every flight. Anything with a second comma, a digit, a
// long tail, or a known suffix is left alone: those are free-text cells, not
// names in inverted order.
func normalizePersonName(name string) string {
	trimmed := strings.TrimSpace(name)
	if strings.Count(trimmed, ",") != 1 {
		return trimmed
	}
	last, first, _ := strings.Cut(trimmed, ",")
	last, first = strings.TrimSpace(last), strings.TrimSpace(first)
	if last == "" || first == "" {
		return trimmed
	}
	if strings.ContainsAny(trimmed, "0123456789") {
		return trimmed
	}
	// A given name plus at most two middle names. Longer means prose.
	given := strings.Fields(first)
	if len(given) == 0 || len(given) > 3 {
		return trimmed
	}
	if nameSuffixes[strings.ToLower(given[len(given)-1])] {
		return trimmed
	}
	return first + " " + last
}

// foreFlightPersonNameRole extracts the name and (optional) role tag from
// a ForeFlight Person cell. ForeFlight encodes crew metadata inside the
// cell as
//
//	name;role;email
//
// (inner semicolons live inside a quoted CSV cell). The email is
// discarded; the role tag — when present — is returned so callers can
// honour it via flightrules.InferLegacyCrew instead of relying on
// positional inference.
func foreFlightPersonNameRole(s string) (name, role string) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", ""
	}
	parts := strings.SplitN(s, ";", 3)
	name = strings.TrimSpace(parts[0])
	if len(parts) >= 2 {
		role = strings.TrimSpace(parts[1])
	}
	return name, role
}

// dateLayouts is a prioritized list of date layouts tried when a mapped
// column's DateFormat hint is absent or does not match. It covers every
// format ninerlog's own CSV export can produce plus common third-party
// logbook formats. For ambiguous slash-separated dates, MM/DD/YYYY is tried
// before DD/MM/YYYY.
var dateLayouts = []string{
	"2006-01-02",                // ISO / ForeFlight / ninerlog YYYY-MM-DD export
	"02.01.2006",                // ninerlog default DD.MM.YYYY export
	"01/02/2006",                // ninerlog MM/DD/YYYY export, FAA export
	"2006-01-02T15:04:05Z07:00", // ISO datetime
	"2006-01-02T15:04:05",
	"2006-01-02 15:04:05",
	"02/01/2006", // DD/MM/YYYY (common in EU spreadsheets)
	"2006/01/02", // YYYY/MM/DD
	"01-02-2006", // MM-DD-YYYY
	"02-01-2006", // DD-MM-YYYY
	"2.1.2006",   // D.M.YYYY (no leading zeros)
	"1/2/2006",   // M/D/YYYY (no leading zeros)
	"02.01.06",   // DD.MM.YY
	"01/02/06",   // MM/DD/YY
	"02-Jan-2006",
	"2 Jan 2006",
	"Jan 2, 2006",
	"January 2, 2006",
}

// parseFlexibleDate parses val as a date, trying the mapping's DateFormat
// hint first (when set) and then falling back through dateLayouts.
func parseFlexibleDate(val, hint string) (time.Time, error) {
	val = strings.TrimSpace(val)
	if hint != "" {
		if t, err := time.Parse(hint, val); err == nil {
			return t, nil
		}
	}
	for _, layout := range dateLayouts {
		if layout == hint {
			continue
		}
		if t, err := time.Parse(layout, val); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("invalid date %q", val)
}

// normalizeDecimalSeparator converts a European-style comma decimal
// separator (e.g. "1,5") to the dot form ("1.5"). A value already containing
// a dot is left untouched.
func normalizeDecimalSeparator(val string) string {
	if strings.Contains(val, ",") && !strings.Contains(val, ".") {
		return strings.Replace(val, ",", ".", 1)
	}
	return val
}

// icaoLikePattern matches values that look like an ICAO/local airport code:
// up to four alphanumeric characters.
var icaoLikePattern = regexp.MustCompile(`^[A-Za-z0-9]{1,4}$`)

// codeShapePattern matches a value shaped like an airport code: 1-10
// letters, digits and hyphens.
var codeShapePattern = regexp.MustCompile(`^[A-Za-z0-9-]{1,10}$`)

// parenCodePattern matches a value ending in an upper-case code in
// parentheses, e.g. "Frankfurt (EDDF)".
var parenCodePattern = regexp.MustCompile(`\(([A-Z0-9-]{3,10})\)$`)

// hasLower reports whether s contains a lower-case letter.
func hasLower(s string) bool {
	return strings.IndexFunc(s, unicode.IsLower) >= 0
}

// leadingICAOPattern matches a value that opens with a bare four-character
// upper-case code followed by free text, e.g. "EDOI Bienenfarm".
//
// The upper-case requirement is what keeps this safe. ICAO codes are always
// written in capitals, while a genuinely named site reads "Golf Course Strip" —
// whose first token is also four alphanumeric characters, but not capitalised,
// so it is left alone.
var leadingICAOPattern = regexp.MustCompile(`^([A-Z0-9]{4})\s+\S`)

// trailingICAOPattern is the mirror image: a value that ends in a bare
// four-character upper-case code, e.g. "Uetersen EDHE".
//
// Vereinsflieger writes every place this way round, and SkyDemon writes the
// same two tokens the other way round, so both orders have to reduce to the
// code. The same upper-case requirement applies and does the same work: a
// trailing word in ordinary case is a name, not a code.
var trailingICAOPattern = regexp.MustCompile(`\S\s+([A-Z0-9]{4})$`)

// normalizeLocation cleans a departure/arrival location from an import row.
// A value shaped like a code resolves exactly to an ICAO code, then to a
// unique local code, and is otherwise upper-cased when <=4 alphanumerics. A
// longer value takes the identifier of the one airport it names, or of the
// code in trailing parentheses. In mixed-case values a leading or trailing
// upper-case 4-char token is the code. Anything else keeps its original
// casing.
func normalizeLocation(val string) string {
	trimmed := strings.TrimSpace(val)
	if codeShapePattern.MatchString(trimmed) {
		if ap := airports.LookupCode(trimmed); ap != nil {
			return ap.ICAO
		}
		if icaoLikePattern.MatchString(trimmed) {
			return strings.ToUpper(trimmed)
		}
		return trimmed
	}
	if ap := airports.LookupByName(trimmed); ap != nil {
		return ap.ICAO
	}
	if m := parenCodePattern.FindStringSubmatch(trimmed); m != nil {
		if ap := airports.LookupCode(m[1]); ap != nil {
			return ap.ICAO
		}
	}

	// A leading four-character upper-case code followed by a name is how
	// SkyDemon writes every place ("EDOI Bienenfarm"); Vereinsflieger writes
	// the name first ("Uetersen EDHE").
	//
	// This has to work without a database lookup. The airport data is fetched
	// at startup and refreshed in the background, so relying on it alone makes
	// the imported value depend on whether that fetch succeeded — the same file
	// would import as "EDOI" on one instance and "EDOI Bienenfarm" on another.
	// Storing the long form is not a crash (the column takes 100 characters)
	// but it is silently wrong: night and solar calculations, distance,
	// cross-country detection and airport statistics all need an exact match.
	if !hasLower(trimmed) {
		return trimmed
	}
	if m := leadingICAOPattern.FindStringSubmatch(trimmed); m != nil {
		return m[1]
	}
	if m := trailingICAOPattern.FindStringSubmatch(trimmed); m != nil {
		return m[1]
	}

	return trimmed
}

func normalizeTime(val string) string {
	// Some logbook exports include a date or full ISO-style timestamp in time
	// columns (e.g. "2026-03-07 16:14:00Z", "2026-03-07T16:14:00Z",
	// "03/07/2026 16:14"). The flights table stores TIME-only values, so extract
	// the wall-clock portion before normalising.
	val = strings.TrimSpace(val)
	if val == "" {
		return val
	}
	// Strip trailing timezone marker.
	val = strings.TrimSuffix(val, "Z")
	val = strings.TrimSuffix(val, "z")
	// If a 'T' separator is present (ISO 8601), keep only what follows it.
	if idx := strings.Index(val, "T"); idx >= 0 {
		val = val[idx+1:]
	}
	// If a space separator is present ("YYYY-MM-DD HH:MM:SS"), keep the last
	// whitespace-separated token (the time-of-day).
	if strings.Contains(val, " ") {
		parts := strings.Fields(val)
		val = parts[len(parts)-1]
	}
	// Drop trailing timezone offsets like "+02:00" or "-0500".
	for _, sep := range []string{"+", "-"} {
		if idx := strings.Index(val, sep); idx > 2 { // ignore leading sign
			val = val[:idx]
			break
		}
	}
	val = strings.TrimSpace(val)

	// Bare four-digit military time, as LogTen Pro writes it: "1003" is 10:03.
	// Without this the value reaches Postgres as "1003" and the whole row
	// fails on a TIME column. Three digits ("930") is the same convention with
	// the leading zero dropped.
	//
	// Out-of-range values are deliberately left untouched rather than coerced:
	// a column that is not really a time (a flight number, a Hobbs reading)
	// should fail visibly instead of silently becoming a plausible clock time.
	if len(val) == 3 || len(val) == 4 {
		if digits := strings.TrimLeft(val, "0123456789"); digits == "" {
			h, _ := strconv.Atoi(val[:len(val)-2])
			m, _ := strconv.Atoi(val[len(val)-2:])
			if h <= 23 && m <= 59 {
				return fmt.Sprintf("%02d:%02d:00", h, m)
			}
		}
	}

	// Handle HH:MM, HH:MM:SS, H:MM
	if len(val) == 4 && val[1] == ':' {
		val = "0" + val // H:MM → 0H:MM
	}
	if len(val) == 5 {
		val += ":00" // HH:MM → HH:MM:00
	}
	return val
}

func parseBoolish(val string, trueValue *string) bool {
	if trueValue != nil {
		return strings.EqualFold(val, *trueValue)
	}
	lower := strings.ToLower(val)
	if lower == "true" || lower == "yes" || lower == "1" || lower == "x" || lower == "y" {
		return true
	}
	// If it's a float > 0, treat as true (ForeFlight PIC column)
	if f, err := strconv.ParseFloat(val, 64); err == nil && f > 0 {
		return true
	}
	return false
}
