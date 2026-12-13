package handlers

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/fjaeckel/ninerlog-api/internal/api/generated"
	"github.com/fjaeckel/ninerlog-api/internal/service/flightrules"
	"github.com/fjaeckel/ninerlog-api/internal/service/importtemplate"
	"github.com/fjaeckel/ninerlog-api/pkg/registration"
	openapi_types "github.com/oapi-codegen/runtime/types"
)

type fieldError struct {
	field   string
	message string
}

// mapRowToFlight maps a CSV/JSON row to a FlightCreate using the provided field mappings.
// aircraftTypes is an optional lookup used to resolve the aircraft type when the source
// row does not provide one. When the lookup has no entry, the registration is used as the
// type as a last-resort fallback.
func mapRowToFlight(row map[string]string, mappings map[string]generated.ImportColumnMapping, aircraftTypes *importTypeLookup) (generated.FlightCreate, []fieldError) {
	flight, _, errs := mapImportRow(row, mappings, nil, aircraftTypes)
	return flight, errs
}

// importRowExtras carries mapped row values that FlightCreate has no field for.
type importRowExtras struct {
	// landingsDay and landingsNight are the file's own split; nil when the
	// row has no value in a mapped split column.
	landingsDay   *int
	landingsNight *int
	// selfSIC is set when the row lists the logbook owner with the SIC role.
	selfSIC bool
}

// mapImportRow is mapRowToFlight plus the template's auxiliary columns (see
// importtemplate.AuxColumns) and the values FlightCreate cannot carry. An
// auxiliary column the mappings assign to a target field is not read as
// auxiliary.
func mapImportRow(row map[string]string, mappings map[string]generated.ImportColumnMapping, aux map[string]importtemplate.AuxField, aircraftTypes *importTypeLookup) (generated.FlightCreate, importRowExtras, []fieldError) {
	var extras importRowExtras
	// The conditionally-required flight fields are optional in the schema;
	// a mapped row always fills them, so they start non-nil here.
	flight := generated.FlightCreate{
		AircraftReg:   new(string),
		DepartureIcao: new(string),
		ArrivalIcao:   new(string),
		OffBlockTime:  new(string),
		OnBlockTime:   new(string),
		Landings:      new(int),
	}
	var errs []fieldError

	// Collect person names from person1-6 fields
	personNames := make(map[string]string) // "person1" → name
	personRoles := make(map[string]string) // "person1" → role tag (ForeFlight only)
	var instructorName string
	var dualReceivedVal float64
	var dualGivenVal float64
	var picLogged bool
	// landingsTotal is tracked separately from the day/night split so the two
	// can be reconciled after the loop. Map iteration order is random, so
	// neither may overwrite the other as it is read.
	landingsTotal := -1
	// timestampDate is the date half of a time column that carried a full
	// timestamp, kept as a fallback for sources with no date column of their
	// own. See the derivation after the loop.
	var timestampDate time.Time

	for col, mapping := range mappings {
		val := strings.TrimSpace(row[col])
		if val == "" {
			continue
		}

		switch mapping.TargetField {
		case "date":
			var hint string
			if mapping.DateFormat != nil {
				hint = *mapping.DateFormat
			}
			t, err := parseFlexibleDate(val, hint)
			if err != nil {
				errs = append(errs, fieldError{"date", fmt.Sprintf("Invalid date '%s'", val)})
			} else {
				flight.Date = openapi_types.Date{Time: t}
			}
		case "aircraftReg":
			*flight.AircraftReg = registration.Canonical(val)
		case "aircraftType":
			flight.AircraftType = strings.ToUpper(val)
		case "departureIcao":
			*flight.DepartureIcao = normalizeLocation(val)
		case "arrivalIcao":
			*flight.ArrivalIcao = normalizeLocation(val)
		case "offBlockTime":
			captureDateFromTimestamp(val, &timestampDate)
			*flight.OffBlockTime = normalizeTime(val)
		case "onBlockTime":
			captureDateFromTimestamp(val, &timestampDate)
			*flight.OnBlockTime = normalizeTime(val)
		case "departureTime":
			captureDateFromTimestamp(val, &timestampDate)
			s := normalizeTime(val)
			flight.DepartureTime = &s
		case "arrivalTime":
			captureDateFromTimestamp(val, &timestampDate)
			s := normalizeTime(val)
			flight.ArrivalTime = &s
		case "totalTime":
			if mins, err := importDuration(val, mapping); err == nil {
				flight.TotalTime = &mins
			} else {
				errs = append(errs, fieldError{"totalTime", fmt.Sprintf("Invalid duration '%s'", val)})
			}
		case "isPic":
			// Kept only as a PIC-while-dual declaration; PIC is derived from crew
			if mins, err := importDuration(val, mapping); err == nil {
				picLogged = mins > 0
			} else {
				picLogged = parseBoolish(val, mapping.TrueValue)
			}
		case "isDual":
			// Track DualReceived for crew role inference
			if mins, err := importDuration(val, mapping); err == nil {
				dualReceivedVal = float64(mins)
			}
		case "nightTime":
			if mins, err := importDuration(val, mapping); err == nil {
				flight.NightTime = &mins
			} else {
				errs = append(errs, fieldError{"nightTime", fmt.Sprintf("Invalid duration '%s'", val)})
			}
		case "crossCountryTime":
			if mins, err := importDuration(val, mapping); err == nil {
				flight.CrossCountryTime = &mins
			} else {
				errs = append(errs, fieldError{"crossCountryTime", fmt.Sprintf("Invalid duration '%s'", val)})
			}
		case "ifrTime":
			if mins, err := importDuration(val, mapping); err == nil {
				flight.IfrTime = &mins
			} else {
				errs = append(errs, fieldError{"ifrTime", fmt.Sprintf("Invalid duration '%s'", val)})
			}
		case "actualInstrumentTime":
			if mins, err := importDuration(val, mapping); err == nil {
				flight.ActualInstrumentTime = &mins
			} else {
				errs = append(errs, fieldError{"actualInstrumentTime", fmt.Sprintf("Invalid duration '%s'", val)})
			}
		case "simulatedInstrumentTime":
			if mins, err := importDuration(val, mapping); err == nil {
				flight.SimulatedInstrumentTime = &mins
			} else {
				errs = append(errs, fieldError{"simulatedInstrumentTime", fmt.Sprintf("Invalid duration '%s'", val)})
			}
		case "holds":
			if n, err := strconv.Atoi(val); err == nil {
				flight.Holds = &n
			} else {
				errs = append(errs, fieldError{"holds", fmt.Sprintf("Invalid number '%s'", val)})
			}
		case "approachesCount":
			if n, err := strconv.Atoi(val); err == nil {
				flight.ApproachesCount = &n
			} else {
				errs = append(errs, fieldError{"approachesCount", fmt.Sprintf("Invalid number '%s'", val)})
			}
		case "isIpc":
			b := parseBoolish(val, nil)
			flight.IsIpc = &b
		case "isFlightReview":
			b := parseBoolish(val, nil)
			flight.IsFlightReview = &b
		case "route":
			flight.Route = &val
		case "landingsDay":
			if n, err := strconv.Atoi(val); err == nil {
				*flight.Landings += n
				extras.landingsDay = addInt(extras.landingsDay, n)
			} else {
				errs = append(errs, fieldError{"landingsDay", fmt.Sprintf("Invalid number '%s'", val)})
			}
		case "landingsNight":
			if n, err := strconv.Atoi(val); err == nil {
				*flight.Landings += n
				extras.landingsNight = addInt(extras.landingsNight, n)
			} else {
				errs = append(errs, fieldError{"landingsNight", fmt.Sprintf("Invalid number '%s'", val)})
			}
		case "landingsTotal":
			if n, err := strconv.Atoi(val); err == nil {
				landingsTotal = n
			} else {
				errs = append(errs, fieldError{"landingsTotal", fmt.Sprintf("Invalid number '%s'", val)})
			}
		case "remarks":
			flight.Remarks = &val
		case "instructorName":
			if isSelfCrewSentinel(val) {
				continue
			}
			instructorName = normalizePersonName(val)
			flight.InstructorName = &instructorName
		case "instructorComments":
			flight.InstructorComments = &val
		case "fstdType":
			if t := strings.TrimSpace(val); t != "" {
				flight.FstdType = &t
			}
		case "simulatedFlightTime":
			if mins, err := importDuration(val, mapping); err == nil {
				flight.SimulatedFlightTime = &mins
			} else {
				errs = append(errs, fieldError{"simulatedFlightTime", fmt.Sprintf("Invalid duration '%s'", val)})
			}
		case "dualGivenTime":
			if mins, err := importDuration(val, mapping); err == nil {
				flight.DualGivenTime = &mins
				dualGivenVal = float64(mins)
			} else {
				errs = append(errs, fieldError{"dualGivenTime", fmt.Sprintf("Invalid duration '%s'", val)})
			}
		case "person1", "person2", "person3", "person4", "person5", "person6":
			slot := string(mapping.TargetField)
			name, role := foreFlightPersonNameRole(val)
			name = normalizePersonName(name)
			if isSelfCrewSentinel(name) {
				// The logbook's owner, not a crew member. Dropping the cell
				// leaves the slot empty, which is what a file that simply
				// omitted the owner would have produced.
				if strings.EqualFold(role, string(generated.SIC)) {
					extras.selfSIC = true
				}
				continue
			}
			personNames[slot], personRoles[slot] = name, role
		}
	}

	// Auxiliary columns; an unparseable or negative cell is skipped.
	for col, field := range aux {
		if m, ok := mappings[col]; ok && m.TargetField != generated.ImportFieldIgnore {
			continue
		}
		val := strings.TrimSpace(row[col])
		if val == "" {
			continue
		}
		switch field {
		case importtemplate.AuxSICTime, importtemplate.AuxMultiPilotTime:
			mins, err := importDuration(val, mappings[col])
			if err != nil || mins < 0 {
				continue
			}
			if field == importtemplate.AuxSICTime {
				flight.SicTime = &mins
			} else {
				flight.MultiPilotTime = &mins
			}
		case importtemplate.AuxTakeoffsDay, importtemplate.AuxTakeoffsNight:
			n, err := strconv.Atoi(val)
			if err != nil || n < 0 {
				continue
			}
			if field == importtemplate.AuxTakeoffsDay {
				flight.TakeoffsDay = &n
			} else {
				flight.TakeoffsNight = &n
			}
		}
	}

	// Drop placeholder midnight timestamps before anything derives from them.
	//
	// Wader pre-fills its time fields with 00:00 and leaves them there when the
	// pilot never records that event: a real export has startTime 11:03 and
	// landingTime 12:04 alongside takeoffTime 00:00 and parkingTime 00:00.
	// Taken literally, an on-block of 00:00 against an off-block of 11:03
	// derives a 777-minute block time for a one-hour flight — and block times
	// take precedence over the file's own total-time column, so the error lands
	// in the logbook silently and inflates career totals.
	//
	// The trade is deliberately lopsided. Being wrong costs one timestamp on a
	// flight that genuinely blocked off at exactly 00:00:00, which then falls
	// back to the file's explicit total — the same number. Not doing it costs a
	// corrupted logbook.
	const placeholderMidnight = "00:00:00"
	if *flight.OffBlockTime == placeholderMidnight {
		*flight.OffBlockTime = ""
	}
	if *flight.OnBlockTime == placeholderMidnight {
		*flight.OnBlockTime = ""
	}
	if flight.DepartureTime != nil && *flight.DepartureTime == placeholderMidnight {
		flight.DepartureTime = nil
	}
	if flight.ArrivalTime != nil && *flight.ArrivalTime == placeholderMidnight {
		flight.ArrivalTime = nil
	}

	// Build crew members from person data via the centralised legacy-crew
	// inference helper.
	inferred := flightrules.InferLegacyCrew(flightrules.LegacyCrewInput{
		Person1:         personNames["person1"],
		Person2:         personNames["person2"],
		Person3:         personNames["person3"],
		Person4:         personNames["person4"],
		Person5:         personNames["person5"],
		Person6:         personNames["person6"],
		Person1Role:     personRoles["person1"],
		Person2Role:     personRoles["person2"],
		Person3Role:     personRoles["person3"],
		Person4Role:     personRoles["person4"],
		Person5Role:     personRoles["person5"],
		Person6Role:     personRoles["person6"],
		InstructorName:  instructorName,
		HasDualReceived: dualReceivedVal > 0,
		HasDualGiven:    dualGivenVal > 0,
	})
	var crewMembers []generated.FlightCrewMemberInput
	for _, m := range inferred {
		crewMembers = append(crewMembers, generated.FlightCrewMemberInput{
			Name: m.Name,
			Role: generated.CrewRole(m.Role),
		})
	}

	if picLogged && dualReceivedVal > 0 {
		flight.IsPic = &picLogged
	}

	if len(crewMembers) > 0 {
		flight.CrewMembers = &crewMembers
	}

	// Reconcile a total-landings column with the day/night split. Formats that
	// carry both (ForeFlight's AllLandings beside its two full-stop columns,
	// MyFlightbook's Landings beside FS Day/Night) count touch-and-go landings
	// only in the total, so taking the larger keeps them instead of silently
	// dropping them — while a file that only has the split is unaffected.
	if landingsTotal > *flight.Landings {
		*flight.Landings = landingsTotal
	}

	// Derive the airports from the route when the source has no separate
	// departure and arrival columns. MyFlightbook stores the whole sector as a
	// single "KSFO KOAK" route string, and the flight would otherwise fail
	// validation on two required fields the file does in fact contain.
	if flight.Route != nil && (*flight.DepartureIcao == "" || *flight.ArrivalIcao == "") {
		if dep, arr := splitRouteEndpoints(*flight.Route); dep != "" {
			if *flight.DepartureIcao == "" {
				*flight.DepartureIcao = dep
			}
			if *flight.ArrivalIcao == "" {
				*flight.ArrivalIcao = arr
			}
		}
	}

	// Derive the flight date from a timestamped time column when the source has
	// no date column at all.
	//
	// SkyDemon exports a "Departure Time"/"Arrival Time" pair and nothing else
	// to date the flight by, so without this every row of a SkyDemon logbook
	// fails on a required field the file does carry — just not in a column of
	// its own. A source that writes a bare clock time ("11:03") yields nothing
	// here and still errors, which is correct: that file genuinely has no date.
	if flight.Date.IsZero() && !timestampDate.IsZero() {
		flight.Date = openapi_types.Date{Time: timestampDate}
	}

	if applyImportedSession(&flight, &extras, &errs) {
		if flight.Date.IsZero() {
			errs = append(errs, fieldError{"date", "Date is required"})
		}
		if n, entries := foreFlightApproaches(row); n > 0 && getIntOrDefault(flight.ApproachesCount, 0) == 0 {
			flight.ApproachesCount = &n
			if len(entries) > 0 {
				flight.Approaches = &entries
			}
		}
		return flight, extras, errs
	}

	// Validate required fields
	if flight.Date.IsZero() {
		errs = append(errs, fieldError{"date", "Date is required"})
	}
	if *flight.AircraftReg == "" {
		errs = append(errs, fieldError{"aircraftReg", "Aircraft registration is required"})
	}
	if flight.AircraftType == "" {
		// Try to resolve the type from the user's aircraft fleet by registration.
		if *flight.AircraftReg != "" && aircraftTypes != nil {
			if t := aircraftTypes.typeFor(*flight.AircraftReg, flight.Date.Time); t != "" {
				flight.AircraftType = t
			}
		}
		if flight.AircraftType == "" {
			// Last-resort fallback: use registration as type so the import does not fail.
			if *flight.AircraftReg != "" {
				flight.AircraftType = *flight.AircraftReg
			} else {
				errs = append(errs, fieldError{"aircraftType", "Aircraft type is required"})
			}
		}
	}
	if *flight.DepartureIcao == "" {
		errs = append(errs, fieldError{"departureIcao", "Departure ICAO is required"})
	}
	if *flight.ArrivalIcao == "" {
		errs = append(errs, fieldError{"arrivalIcao", "Arrival ICAO is required"})
	}

	// ForeFlight: parse Approach1-6 columns into structured approach entries
	// and sum the per-cell counts into ApproachesCount. Each cell follows the
	// ForeFlight structured form "count;type;runway;airport;notes"; free-text
	// cells (e.g. "ILS RWY 23" from older exports) are still counted as one
	// approach with type "Other".
	if flight.ApproachesCount == nil || *flight.ApproachesCount == 0 {
		approachCount, approaches := foreFlightApproaches(row)
		if approachCount > 0 {
			flight.ApproachesCount = &approachCount
		}
		if len(approaches) > 0 && flight.Approaches == nil {
			flight.Approaches = &approaches
		}
	}

	// ForeFlight: pre-derive IFR time from actual + simulated instrument when
	// not explicitly set (flightrules.EffectiveIFRTime), capped at the
	// effective total time.
	if (flight.IfrTime == nil || *flight.IfrTime == 0) && (flight.ActualInstrumentTime != nil || flight.SimulatedInstrumentTime != nil) {
		var ifrTotal int
		if flight.ActualInstrumentTime != nil {
			ifrTotal += *flight.ActualInstrumentTime
		}
		if flight.SimulatedInstrumentTime != nil {
			ifrTotal += *flight.SimulatedInstrumentTime
		}
		totalCap := 0
		if *flight.OffBlockTime != "" && *flight.OnBlockTime != "" {
			if m, err := calculateBlockTime(*flight.OffBlockTime, *flight.OnBlockTime); err == nil {
				totalCap = m
			}
		}
		if totalCap == 0 && flight.TotalTime != nil {
			totalCap = *flight.TotalTime
		}
		if totalCap > 0 && ifrTotal > totalCap {
			ifrTotal = totalCap
		}
		if ifrTotal > 0 {
			flight.IfrTime = &ifrTotal
		}
	}

	return flight, extras, errs
}

// applyImportedSession turns a row with simulator time into an FSTD session
// and reports whether it did. A row that also carries a different flight time
// gets an error and stays a flight.
func applyImportedSession(flight *generated.FlightCreate, extras *importRowExtras, errs *[]fieldError) bool {
	sim := getIntOrDefault(flight.SimulatedFlightTime, 0)
	if sim <= 0 {
		flight.SimulatedFlightTime = nil
		flight.FstdType = nil
		return false
	}

	flightTime := importedTotalTime(*flight)
	if flightTime > 0 && flightTime != sim {
		*errs = append(*errs, fieldError{"simulatedFlightTime",
			"Row has both flight time and simulator time; log the simulator session on its own row, or skip the simulator column"})
		return false
	}

	device := strings.TrimSpace(safeStr(flight.FstdType))
	if device == "" {
		device = flight.AircraftType
	}
	if flight.AircraftType == "" {
		flight.AircraftType = strings.ToUpper(device)
	}
	if device == "" {
		*errs = append(*errs, fieldError{"fstdType", "Simulator type or aircraft type is required"})
	} else {
		flight.FstdType = &device
	}

	isSim := true
	flight.IsSimulator = &isSim
	flight.AircraftReg = nil
	flight.DepartureIcao, flight.ArrivalIcao, flight.Route = nil, nil, nil
	flight.OffBlockTime, flight.OnBlockTime = nil, nil
	flight.DepartureTime, flight.ArrivalTime = nil, nil
	flight.TotalTime, flight.NightTime, flight.CrossCountryTime = nil, nil, nil
	flight.IfrTime, flight.ActualInstrumentTime = nil, nil
	flight.SicTime, flight.MultiPilotTime, flight.DualGivenTime = nil, nil, nil
	flight.Landings, flight.TakeoffsDay, flight.TakeoffsNight = nil, nil, nil
	flight.IsPic = nil
	*extras = importRowExtras{}
	return true
}

// importedSessionRow reports whether a row maps to an FSTD session.
func importedSessionRow(row map[string]string, mappings map[string]generated.ImportColumnMapping) bool {
	flight, _, _ := mapImportRow(row, mappings, nil, nil)
	return isSimulatorCreate(&flight)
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

// addInt returns p + n, treating a nil p as zero.
func addInt(p *int, n int) *int {
	sum := n
	if p != nil {
		sum += *p
	}
	return &sum
}

// importedTotalTime returns a mapped row's block time, or its total-time
// column when it has no block times.
func importedTotalTime(flight generated.FlightCreate) int {
	if off, on := safeStr(flight.OffBlockTime), safeStr(flight.OnBlockTime); off != "" && on != "" {
		total, _ := calculateBlockTime(off, on)
		return total
	}
	return getIntOrDefault(flight.TotalTime, 0)
}

// captureDateFromTimestamp records the date half of a time cell that carries a
// full timestamp, so a source with no date column can still date its flights.
// The first usable value wins; a bare clock time contributes nothing.
func captureDateFromTimestamp(val string, dest *time.Time) {
	if !dest.IsZero() {
		return
	}
	val = strings.TrimSpace(val)
	if val == "" {
		return
	}
	// Split the date half off an ISO ("2026-08-11T11:03:00Z") or
	// space-separated ("2026-08-11 11:03", "11/08/2026 11:03") timestamp. A
	// value with neither separator is a clock time, not a timestamp.
	var datePart string
	if idx := strings.Index(val, "T"); idx > 0 {
		datePart = val[:idx]
	} else if fields := strings.Fields(val); len(fields) > 1 {
		datePart = fields[0]
	} else {
		return
	}
	if t, err := parseFlexibleDate(datePart, ""); err == nil {
		*dest = t
	}
}

// routeSeparators splits a route string on the punctuation logbooks use between
// waypoints: whitespace, hyphens, arrows, slashes and commas.
var routeSeparators = regexp.MustCompile(`[\s,;/>-]+`)

// splitRouteEndpoints returns the first and last waypoint of a route string.
// A single-waypoint route (a local flight, logged as just "KSFO") yields that
// waypoint as both endpoints, which is how such a flight is logged by hand.
// An empty or unusable route yields two empty strings.
func splitRouteEndpoints(route string) (dep, arr string) {
	var tokens []string
	for _, tok := range routeSeparators.Split(strings.TrimSpace(route), -1) {
		if tok = strings.TrimSpace(tok); tok != "" {
			tokens = append(tokens, tok)
		}
	}
	switch len(tokens) {
	case 0:
		return "", ""
	case 1:
		loc := normalizeLocation(tokens[0])
		return loc, loc
	default:
		return normalizeLocation(tokens[0]), normalizeLocation(tokens[len(tokens)-1])
	}
}
