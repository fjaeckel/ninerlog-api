package handlers

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/fjaeckel/ninerlog-api/internal/api/generated"
	"github.com/fjaeckel/ninerlog-api/internal/models"
	"github.com/fjaeckel/ninerlog-api/internal/service/flightcalc"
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
	picOverride   *bool
	dualOverride  *bool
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
	// Conditionally-required fields start non-nil.
	flight := generated.FlightCreate{
		AircraftReg:   new(string),
		DepartureIcao: new(string),
		ArrivalIcao:   new(string),
		OffBlockTime:  new(string),
		OnBlockTime:   new(string),
		Landings:      new(int),
	}
	var errs []fieldError

	// setDuration parses val into *dst, or records an invalid-duration error.
	setDuration := func(dst **int, val string, m generated.ImportColumnMapping) bool {
		mins, err := importDuration(val, m)
		if err != nil {
			errs = append(errs, fieldError{string(m.TargetField), fmt.Sprintf("Invalid duration '%s'", val)})
			return false
		}
		*dst = &mins
		return true
	}
	// parseCount parses val as an integer, or records an invalid-number error.
	parseCount := func(val string, m generated.ImportColumnMapping) (int, bool) {
		n, err := strconv.Atoi(val)
		if err != nil {
			errs = append(errs, fieldError{string(m.TargetField), fmt.Sprintf("Invalid number '%s'", val)})
		}
		return n, err == nil
	}
	// setTime stores the normalised clock time of val in *dst.
	setTime := func(dst *string, val string, timestampDate *time.Time) {
		captureDateFromTimestamp(val, timestampDate)
		*dst = normalizeTime(val)
	}

	personNames := make(map[string]string) // "person1" → name
	personRoles := make(map[string]string) // "person1" → role tag
	var instructorName string
	var dualReceived, dualGiven int
	var picLogged bool
	// landingsTotal is reconciled with the day/night split after the loop.
	landingsTotal := -1
	// timestampDate is the date half of a timestamped time column.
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
			setTime(flight.OffBlockTime, val, &timestampDate)
		case "onBlockTime":
			setTime(flight.OnBlockTime, val, &timestampDate)
		case "departureTime":
			flight.DepartureTime = new(string)
			setTime(flight.DepartureTime, val, &timestampDate)
		case "arrivalTime":
			flight.ArrivalTime = new(string)
			setTime(flight.ArrivalTime, val, &timestampDate)
		case "flightTimeMethod":
			method := generated.FlightTimeMethod(strings.ToLower(val))
			if method != generated.FlightTimeMethodBlock && method != generated.FlightTimeMethodHobbs && method != generated.FlightTimeMethodManual {
				errs = append(errs, fieldError{"flightTimeMethod", models.ErrFlightTimeMethod.Error()})
			}
			flight.FlightTimeMethod = &method
		case "hobbsStart", "hobbsEnd":
			if reading, err := models.ParseHobbsReading(val); err != nil {
				errs = append(errs, fieldError{string(mapping.TargetField), err.Error()})
			} else if mapping.TargetField == "hobbsStart" {
				flight.HobbsStartTenths = &reading
			} else {
				flight.HobbsEndTenths = &reading
			}
		case "manualTotalTime":
			setDuration(&flight.ManualTotalTime, val, mapping)
		case "picTime":
			setDuration(&flight.PicTime, val, mapping)
		case "dualTime":
			setDuration(&flight.DualTime, val, mapping)
			if flight.DualTime != nil {
				dualReceived = *flight.DualTime
			}
		case "picTimeOverride", "dualTimeOverride":
			flag, err := strconv.ParseBool(val)
			if err != nil {
				errs = append(errs, fieldError{string(mapping.TargetField), "Invalid override flag"})
			} else if mapping.TargetField == "picTimeOverride" {
				extras.picOverride = &flag
			} else {
				extras.dualOverride = &flag
			}
		case "totalTime":
			setDuration(&flight.TotalTime, val, mapping)
		case "isPic":
			// PIC-while-dual declaration only; PIC is derived from crew.
			if mins, err := importDuration(val, mapping); err == nil {
				picLogged = mins > 0
			} else {
				picLogged = parseBoolish(val, mapping.TrueValue)
			}
		case "isDual":
			if mins, err := importDuration(val, mapping); err == nil {
				dualReceived = mins
			}
		case "nightTime":
			setDuration(&flight.NightTime, val, mapping)
		case "crossCountryTime":
			setDuration(&flight.CrossCountryTime, val, mapping)
		case "ifrTime":
			setDuration(&flight.IfrTime, val, mapping)
		case "actualInstrumentTime":
			setDuration(&flight.ActualInstrumentTime, val, mapping)
		case "simulatedInstrumentTime":
			setDuration(&flight.SimulatedInstrumentTime, val, mapping)
		case "simulatedFlightTime":
			setDuration(&flight.SimulatedFlightTime, val, mapping)
		case "dualGivenTime":
			if setDuration(&flight.DualGivenTime, val, mapping) {
				dualGiven = *flight.DualGivenTime
			}
		case "holds":
			if n, ok := parseCount(val, mapping); ok {
				flight.Holds = &n
			}
		case "approachesCount":
			if n, ok := parseCount(val, mapping); ok {
				flight.ApproachesCount = &n
			}
		case "landingsDay":
			if n, ok := parseCount(val, mapping); ok {
				*flight.Landings += n
				extras.landingsDay = addInt(extras.landingsDay, n)
			}
		case "landingsNight":
			if n, ok := parseCount(val, mapping); ok {
				*flight.Landings += n
				extras.landingsNight = addInt(extras.landingsNight, n)
			}
		case "landingsTotal":
			if n, ok := parseCount(val, mapping); ok {
				landingsTotal = n
			}
		case "isIpc":
			flight.IsIpc = ptrBool(parseBoolish(val, nil))
		case "isFlightReview":
			flight.IsFlightReview = ptrBool(parseBoolish(val, nil))
		case "route":
			flight.Route = &val
		case "remarks":
			flight.Remarks = &val
		case "instructorName":
			if !isSelfCrewSentinel(val) {
				instructorName = normalizePersonName(val)
				flight.InstructorName = &instructorName
			}
		case "instructorComments":
			flight.InstructorComments = &val
		case "fstdType":
			flight.FstdType = &val
		case "person1", "person2", "person3", "person4", "person5", "person6":
			name, role := foreFlightPersonNameRole(val)
			name = normalizePersonName(name)
			if isSelfCrewSentinel(name) {
				// Logbook owner: dropped from crew, an SIC role is kept.
				if strings.EqualFold(role, string(generated.SIC)) {
					extras.selfSIC = true
				}
				continue
			}
			slot := string(mapping.TargetField)
			personNames[slot], personRoles[slot] = name, role
		}
	}

	applyAuxColumns(&flight, row, mappings, aux)
	clearPlaceholderMidnight(&flight)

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
		HasDualReceived: dualReceived > 0,
		HasDualGiven:    dualGiven > 0,
	})
	if len(inferred) > 0 {
		crew := make([]generated.FlightCrewMemberInput, 0, len(inferred))
		for _, m := range inferred {
			crew = append(crew, generated.FlightCrewMemberInput{Name: m.Name, Role: generated.CrewRole(m.Role)})
		}
		flight.CrewMembers = &crew
	}

	if picLogged && dualReceived > 0 {
		flight.IsPic = &picLogged
	}

	// The larger of the total-landings column and the day/night split wins.
	if landingsTotal > *flight.Landings {
		*flight.Landings = landingsTotal
	}

	// Missing airports come from the route's endpoints.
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

	// A missing date comes from a timestamped time column.
	if flight.Date.IsZero() && !timestampDate.IsZero() {
		flight.Date = openapi_types.Date{Time: timestampDate}
	}

	// ForeFlight Approach1-6 columns, when no approach count is mapped.
	if getIntOrDefault(flight.ApproachesCount, 0) == 0 {
		if n, entries := foreFlightApproaches(row); n > 0 {
			flight.ApproachesCount = &n
			if len(entries) > 0 {
				flight.Approaches = &entries
			}
		}
	}

	isSession := applyImportedSession(&flight, &extras, &errs)
	if flight.Date.IsZero() {
		errs = append(errs, fieldError{"date", "Date is required"})
	}
	if isSession {
		checkImportedSessionSource(&flight, &errs)
		return flight, extras, errs
	}

	if *flight.AircraftReg == "" {
		errs = append(errs, fieldError{"aircraftReg", "Aircraft registration is required"})
	}
	if flight.AircraftType == "" && *flight.AircraftReg != "" {
		flight.AircraftType = aircraftTypes.typeFor(*flight.AircraftReg, flight.Date.Time)
	}
	if flight.AircraftType == "" {
		if *flight.AircraftReg != "" {
			// Last-resort fallback: the registration as type.
			flight.AircraftType = *flight.AircraftReg
		} else {
			errs = append(errs, fieldError{"aircraftType", "Aircraft type is required"})
		}
	}
	if *flight.DepartureIcao == "" {
		errs = append(errs, fieldError{"departureIcao", "Departure ICAO is required"})
	}
	if *flight.ArrivalIcao == "" {
		errs = append(errs, fieldError{"arrivalIcao", "Arrival ICAO is required"})
	}

	resolveImportedFlightTime(&flight, mappings, extras, &errs)
	deriveImportedIFRTime(&flight)
	return flight, extras, errs
}

// importMaxRowMinutes bounds a row's Hobbs difference and entered total.
const importMaxRowMinutes = 24 * 60

// resolveImportedFlightTime sets the row's flight-time method and total. An
// unset method is hobbs when the row has a meter reading, manual when it has
// an entered total, and block otherwise.
func resolveImportedFlightTime(flight *generated.FlightCreate, mappings map[string]generated.ImportColumnMapping, extras importRowExtras, errs *[]fieldError) {
	if flight.FlightTimeMethod == nil {
		method := generated.FlightTimeMethodBlock
		switch {
		case flight.HobbsStartTenths != nil || flight.HobbsEndTenths != nil:
			method = generated.FlightTimeMethodHobbs
		case flight.ManualTotalTime != nil:
			method = generated.FlightTimeMethodManual
		}
		flight.FlightTimeMethod = &method
	}
	policy := generated.Calculated
	for _, mapping := range mappings {
		if mapping.TargetField == "totalTime" && mapping.TotalTimePolicy != nil {
			policy = *mapping.TotalTimePolicy
		}
	}
	if !policy.Valid() {
		*errs = append(*errs, fieldError{"totalTime", "Invalid total-time conflict policy"})
	}
	if *flight.FlightTimeMethod == generated.FlightTimeMethodManual && flight.ManualTotalTime == nil {
		flight.ManualTotalTime = flight.TotalTime
	}
	source := models.Flight{
		FlightTimeMethod: string(*flight.FlightTimeMethod),
		OffBlockTime:     flight.OffBlockTime, OnBlockTime: flight.OnBlockTime,
		HobbsStartTenths: flight.HobbsStartTenths, HobbsEndTenths: flight.HobbsEndTenths,
		ManualTotalTime: flight.ManualTotalTime,
	}
	if minutes, err := flightcalc.ResolveFlightMinutes(&source); err != nil {
		switch {
		case errors.Is(err, models.ErrManualTime):
			*errs = append(*errs, fieldError{"manualTotalTime", err.Error()})
		case errors.Is(err, models.ErrHobbsReadings), errors.Is(err, models.ErrHobbsOrder):
			*errs = append(*errs, fieldError{"hobbsEnd", err.Error()})
		}
	} else if source.ManualTotalTime == nil && source.FlightTimeMethod == models.FlightTimeHobbs && minutes > importMaxRowMinutes {
		*errs = append(*errs, fieldError{"hobbsEnd", fmt.Sprintf("Hobbs difference of %s exceeds 24:00 for one flight", fmtDecTotal(minutes))})
	} else if source.ManualTotalTime != nil && minutes > importMaxRowMinutes {
		*errs = append(*errs, fieldError{"manualTotalTime", fmt.Sprintf("Entered flight time of %s exceeds 24:00 for one flight", fmtDecTotal(minutes))})
	} else if source.ManualTotalTime != nil || flight.TotalTime == nil || *flight.TotalTime == minutes || policy == generated.Calculated {
		flight.TotalTime = &minutes
	} else if policy == generated.Recorded {
		if *flight.TotalTime > importMaxRowMinutes {
			*errs = append(*errs, fieldError{"totalTime", fmt.Sprintf("Recorded flight time of %s exceeds 24:00 for one flight", fmtDecTotal(*flight.TotalTime))})
		}
		flight.ManualTotalTime = flight.TotalTime
	} else {
		*errs = append(*errs, fieldError{"totalTime", fmt.Sprintf("Recorded total %d min differs from calculated %d min; choose which total to use", *flight.TotalTime, minutes)})
	}

	if extras.picOverride != nil && !*extras.picOverride {
		flight.PicTime = nil
	}
	if extras.dualOverride != nil && !*extras.dualOverride {
		flight.DualTime = nil
	}
	resolveImportedCredits(flight, errs)
}

// resolveImportedCredits rejects an entered PIC or dual credit above the row's
// total, and declares the row PIC-while-dual when both credits are positive
// and together exceed the total.
func resolveImportedCredits(flight *generated.FlightCreate, errs *[]fieldError) {
	total := getIntOrDefault(flight.TotalTime, 0)
	if total <= 0 {
		return
	}
	pic, dual := getIntOrDefault(flight.PicTime, 0), getIntOrDefault(flight.DualTime, 0)
	if pic > total {
		*errs = append(*errs, fieldError{"picTime", fmt.Sprintf("PIC time %s exceeds the flight time %s", fmtDecTotal(pic), fmtDecTotal(total))})
	}
	if dual > total {
		*errs = append(*errs, fieldError{"dualTime", fmt.Sprintf("Dual received %s exceeds the flight time %s", fmtDecTotal(dual), fmtDecTotal(total))})
	}
	if pic > 0 && dual > 0 && pic+dual > total && flight.IsPic == nil {
		declared := true
		flight.IsPic = &declared
	}
}

// checkImportedSessionSource rejects a time source other than block on an
// FSTD session row.
func checkImportedSessionSource(flight *generated.FlightCreate, errs *[]fieldError) {
	switch {
	case flight.FlightTimeMethod != nil && *flight.FlightTimeMethod == generated.FlightTimeMethodManual || flight.ManualTotalTime != nil:
		*errs = append(*errs, fieldError{"manualTotalTime", models.ErrManualMethod.Error()})
	case flight.FlightTimeMethod != nil && *flight.FlightTimeMethod != generated.FlightTimeMethodBlock || flight.HobbsStartTenths != nil || flight.HobbsEndTenths != nil:
		*errs = append(*errs, fieldError{"flightTimeMethod", models.ErrHobbsMethod.Error()})
	}
}

// applyAuxColumns reads the template's auxiliary columns into flight; an
// unparseable or negative cell, or a column mapped to a target field, is skipped.
func applyAuxColumns(flight *generated.FlightCreate, row map[string]string, mappings map[string]generated.ImportColumnMapping, aux map[string]importtemplate.AuxField) {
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
}

// placeholderMidnight is the time value treated as an unrecorded event.
const placeholderMidnight = "00:00:00"

// clearPlaceholderMidnight blanks block times and drops departure/arrival
// times that equal placeholderMidnight.
func clearPlaceholderMidnight(flight *generated.FlightCreate) {
	if *flight.OffBlockTime == placeholderMidnight {
		*flight.OffBlockTime = ""
	}
	if *flight.OnBlockTime == placeholderMidnight {
		*flight.OnBlockTime = ""
	}
	if safeStr(flight.DepartureTime) == placeholderMidnight {
		flight.DepartureTime = nil
	}
	if safeStr(flight.ArrivalTime) == placeholderMidnight {
		flight.ArrivalTime = nil
	}
}

// deriveImportedIFRTime sets an unset or zero IFR time to actual plus
// simulated instrument time, capped at block time or else total time.
func deriveImportedIFRTime(flight *generated.FlightCreate) {
	if getIntOrDefault(flight.IfrTime, 0) != 0 || (flight.ActualInstrumentTime == nil && flight.SimulatedInstrumentTime == nil) {
		return
	}
	ifrTotal := getIntOrDefault(flight.ActualInstrumentTime, 0) + getIntOrDefault(flight.SimulatedInstrumentTime, 0)
	totalCap := getIntOrDefault(flight.TotalTime, 0)
	if totalCap > 0 && ifrTotal > totalCap {
		ifrTotal = totalCap
	}
	if ifrTotal > 0 {
		flight.IfrTime = &ifrTotal
	}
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

// addInt returns p + n, treating a nil p as zero.
func addInt(p *int, n int) *int {
	sum := n
	if p != nil {
		sum += *p
	}
	return &sum
}

// importedTotalTime returns a mapped row's resolved total for a non-block
// method, else its block time, or its total-time
// column when it has no block times.
func importedTotalTime(flight generated.FlightCreate) int {
	if flight.FlightTimeMethod != nil && *flight.FlightTimeMethod != generated.FlightTimeMethodBlock {
		return getIntOrDefault(flight.TotalTime, 0)
	}
	if off, on := safeStr(flight.OffBlockTime), safeStr(flight.OnBlockTime); off != "" && on != "" {
		total, _ := calculateBlockTime(off, on)
		return total
	}
	return getIntOrDefault(flight.TotalTime, 0)
}

// captureDateFromTimestamp records the date half of a time cell that carries a
// full timestamp in an unset dest; a bare clock time contributes nothing.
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
	if len(tokens) == 0 {
		return "", ""
	}
	return normalizeLocation(tokens[0]), normalizeLocation(tokens[len(tokens)-1])
}
