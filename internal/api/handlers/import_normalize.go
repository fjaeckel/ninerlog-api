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

// foreFlightApproaches sums a row's Approach1-6 columns.
func foreFlightApproaches(row map[string]string) (int, []generated.ApproachEntryInput) {
	count := 0
	var approaches []generated.ApproachEntryInput
	for _, key := range []string{"Approach1", "Approach2", "Approach3", "Approach4", "Approach5", "Approach6"} {
		entry, n := parseForeFlightApproach(row[key])
		if n == 0 {
			continue
		}
		count += n
		if entry != nil {
			approaches = append(approaches, *entry)
		}
	}
	return count, approaches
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

// isSelfCrewSentinel reports whether a crew cell is exactly the word SELF
// (any case), naming the logbook's owner rather than another person.
func isSelfCrewSentinel(name string) bool {
	return strings.EqualFold(strings.TrimSpace(name), "SELF")
}

// nameSuffixes are the trailing name parts that are not given names.
var nameSuffixes = map[string]bool{
	"jr": true, "jr.": true, "sr": true, "sr.": true,
	"ii": true, "iii": true, "iv": true,
	"phd": true, "ph.d.": true, "md": true, "m.d.": true,
}

// normalizePersonName rewrites a "Surname, First" crew name into "First
// Surname", and leaves everything else exactly as written: anything without
// exactly one comma, with a digit, with more than three given names, or with
// a trailing name suffix.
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
	given := strings.Fields(first)
	if len(given) == 0 || len(given) > 3 {
		return trimmed
	}
	if nameSuffixes[strings.ToLower(given[len(given)-1])] {
		return trimmed
	}
	return first + " " + last
}

// foreFlightPersonNameRole extracts the name and optional role tag from a
// ForeFlight Person cell of the form
//
//	name;role;email
//
// The email is discarded.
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
var leadingICAOPattern = regexp.MustCompile(`^([A-Z0-9]{4})\s+\S`)

// trailingICAOPattern matches a value that ends in a bare four-character
// upper-case code, e.g. "Uetersen EDHE".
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

// normalizeTime extracts the wall-clock part of a time cell, which may be a
// full timestamp, and rewrites military time, H:MM and HH:MM as HH:MM:SS.
func normalizeTime(val string) string {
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

	// Three- or four-digit military time; out-of-range values are left as is.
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

// parseBoolish reports whether val equals trueValue when set, and otherwise
// whether val is a yes-like word or a positive number.
func parseBoolish(val string, trueValue *string) bool {
	if trueValue != nil {
		return strings.EqualFold(val, *trueValue)
	}
	switch strings.ToLower(val) {
	case "true", "yes", "1", "x", "y":
		return true
	}
	f, err := strconv.ParseFloat(val, 64)
	return err == nil && f > 0
}
