package flightcalc

import (
	"math"
	"strings"
	"time"

	"github.com/fjaeckel/ninerlog-api/internal/airports"
	"github.com/fjaeckel/ninerlog-api/internal/models"
	"github.com/fjaeckel/ninerlog-api/internal/service/flightrules"
	"github.com/fjaeckel/ninerlog-api/pkg/solar"
)

// Role enum + classification live in internal/service/flightrules; this
// package keeps thin aliases for its internal call sites.
type userPilotRole = flightrules.Role

const (
	rolePIC           = flightrules.RolePIC
	roleDualReceiving = flightrules.RoleDualReceiving
	roleDualGiving    = flightrules.RoleDualGiving
	roleSIC           = flightrules.RoleSIC
	rolePassenger     = flightrules.RolePassenger
)

// ApplyAutoCalculations computes all auto-calculated fields on a flight.
// Fields with manual override flags set are not overwritten.
//
// userName is the authenticated user's display name, used to decide whether
// an Instructor crew member is the user themselves (→ Dual given) or a third
// party (→ Dual received), and likewise whether an Examiner is a third party
// (→ Dual received) or the user themselves (→ PIC). When userName is empty,
// any Instructor or Examiner crew member is treated as a third party (Dual
// received).
//
// aircraft carries the fleet facts for the registration flown; pass nil when
// the registration has no fleet entry. Co-pilot and multi-pilot time are
// derived from it, so an unknown aircraft is treated as single-pilot and
// never has co-pilot time invented for it.
func ApplyAutoCalculations(flight *models.Flight, userName string, aircraft *flightrules.AircraftFacts) {
	if flight.IsSimulator {
		applySessionCalculations(flight)
		return
	}

	// An entered or Hobbs total is resolved from its source; a zero block
	// total is recovered from the block times; a non-zero one is kept.
	switch {
	case flight.ManualTotalTime != nil || models.EffectiveFlightTimeMethod(flight.FlightTimeMethod) != models.FlightTimeBlock:
		if minutes, err := ResolveFlightMinutes(flight); err == nil {
			flight.TotalTime = minutes
		}
	case flight.TotalTime == 0:
		flight.TotalTime = blockMinutes(flight)
	}

	role := determineUserRole(flight, userName, aircraft)
	if role == rolePassenger {
		if flight.PICTimeOverride && flight.PICTime > 0 {
			role = rolePIC
		} else if flight.DualTimeOverride && flight.DualTime > 0 {
			role = roleDualReceiving
		}
	}
	if role == rolePIC && flight.IsPICWhileDual() && flight.DualTimeOverride && flight.DualTime > 0 {
		role = roleDualReceiving
	}
	flight.IsPassenger = role == rolePassenger
	if flight.IsPassenger {
		applyPassengerCalculations(flight)
		return
	}

	// 0. Auto-determine PIC/Dual from crew + user role
	calculatePICDual(flight, role)

	// 1. Night time — auto-calculate from departure/arrival times + sunset/sunrise
	if !flight.NightTimeOverride {
		calculateNightTime(flight)
	}

	// 2. Landing day/night split from total landings
	if !flight.LandingsDayOverride && !flight.LandingsNightOverride {
		calculateLandingSplit(flight)
	}
	flight.AllLandings = flight.LandingsDay + flight.LandingsNight

	// 3. Solo time
	calculateSoloTime(flight, userName)

	// 4. Cross-country time
	if !flight.CrossCountryTimeOverride {
		calculateCrossCountryTime(flight)
	}

	// 5. Distance from airport coordinates
	calculateDistance(flight)

	// 6. Day/night takeoff split
	if !flight.TakeoffsDayOverride && !flight.TakeoffsNightOverride {
		calculateTakeoffSplit(flight)
	}

	// 7. SIC time: auto-calculated when the user is the co-pilot
	calculateSICTime(flight, role)

	// 8. Dual given: only when the user is acting as instructor
	calculateDualGivenTime(flight, role)

	// 8b. Multi-pilot time: auto-filled when a two-pilot crew flies a
	//     multi-pilot aircraft
	calculateMultiPilotTime(flight, role, aircraft)

	// 9. IFR time: if user did not set it explicitly, derive from
	//    Actual + Simulated instrument (capped at TotalTime).
	flight.IFRTime = flightrules.EffectiveIFRTime(flight)
}

// applySessionCalculations normalises an FSTD session. The device is not
// flown between places, so route, block and pilot-function fields are
// cleared; the session duration in SimulatedFlightTime and the instrument
// work (approaches, holds, simulated instrument time) are kept.
func applySessionCalculations(flight *models.Flight) {
	flight.TotalTime = 0
	flight.IsPIC = false
	flight.IsDual = false
	flight.PICTime = 0
	flight.DualTime = 0
	flight.SICTime = 0
	flight.DualGivenTime = 0
	flight.MultiPilotTime = 0
	flight.PICUSTime = 0
	flight.SPICTime = 0
	flight.ExaminerTime = 0
	flight.ReliefTime = 0
	flight.SoloTime = 0
	flight.CrossCountryTime = 0
	flight.NightTime = 0
	flight.IFRTime = 0
	flight.LandingsDay = 0
	flight.LandingsNight = 0
	flight.AllLandings = 0
	flight.TakeoffsDay = 0
	flight.TakeoffsNight = 0
	flight.Distance = 0
	flight.AircraftReg = ""
	flight.DepartureICAO = nil
	flight.ArrivalICAO = nil
	flight.OffBlockTime = nil
	flight.OnBlockTime = nil
	flight.DepartureTime = nil
	flight.ArrivalTime = nil
	flight.Route = nil
	flight.LaunchMethod = nil

	if flight.SimulatedInstrumentTime > flight.SimulatedFlightTime {
		flight.SimulatedInstrumentTime = flight.SimulatedFlightTime
	}
	// Actual instrument time requires real IMC.
	flight.ActualInstrumentTime = 0
}

// applyPassengerCalculations normalises a flight the user was carried on.
// Route, block times and distance are kept as the record of the trip; every
// flight-time, pilot-function, landing and instrument column is cleared.
func applyPassengerCalculations(flight *models.Flight) {
	flight.TotalTime = 0
	flight.IsPIC = false
	flight.IsDual = false
	flight.PICTime = 0
	flight.DualTime = 0
	flight.SICTime = 0
	flight.DualGivenTime = 0
	flight.MultiPilotTime = 0
	flight.PICUSTime = 0
	flight.SPICTime = 0
	flight.ExaminerTime = 0
	flight.ReliefTime = 0
	flight.SoloTime = 0
	flight.CrossCountryTime = 0
	flight.NightTime = 0
	flight.IFRTime = 0
	flight.LandingsDay = 0
	flight.LandingsNight = 0
	flight.AllLandings = 0
	flight.TakeoffsDay = 0
	flight.TakeoffsNight = 0
	flight.ActualInstrumentTime = 0
	flight.SimulatedInstrumentTime = 0
	flight.SimulatedFlightTime = 0
	flight.Holds = 0
	flight.Approaches = nil
	flight.ApproachesCount = 0

	calculateDistance(flight)
}

// blockMinutes returns the off-block to on-block duration in minutes, or 0
// when either block time is absent or unparseable. Times after midnight are
// treated as the following day.
func blockMinutes(flight *models.Flight) int {
	if flight.OffBlockTime == nil || flight.OnBlockTime == nil {
		return 0
	}
	off, err := parseTimeOfDay(flight.Date, *flight.OffBlockTime)
	if err != nil {
		return 0
	}
	on, err := parseTimeOfDay(flight.Date, *flight.OnBlockTime)
	if err != nil {
		return 0
	}
	if !on.After(off) {
		on = on.Add(24 * time.Hour)
	}
	return int(on.Sub(off).Minutes())
}

// determineUserRole is a thin wrapper over flightrules.DetermineRole.
func determineUserRole(flight *models.Flight, userName string, aircraft *flightrules.AircraftFacts) userPilotRole {
	return flightrules.DetermineRole(flight, userName, aircraft)
}

// declaredFunctionTime returns the pilot-declared function minutes — PICUS,
// SPIC and cruise relief — that carve out of the derived function time for
// the resolved role. Examiner time overlays and is not part of the carve.
func declaredFunctionTime(flight *models.Flight) int {
	return flight.PICUSTime + flight.SPICTime + flight.ReliefTime
}

// derivedFunctionMinutes returns the block time left for the derived function
// column after the declared function times are carved out, floored at zero.
func derivedFunctionMinutes(flight *models.Flight) int {
	m := flight.TotalTime - declaredFunctionTime(flight)
	if m < 0 {
		return 0
	}
	return m
}

// calculatePICDual sets PIC/Dual flags and times based on the resolved user
// role. A user giving instruction is also PIC of the flight. A user flying
// as co-pilot (SIC) on a multi-pilot operation logs neither PIC nor Dual —
// only the designated PIC logs PIC time (AMC1 FCL.050). A passenger logs no
// pilot function time at all. Declared PICUS/SPIC/relief minutes are carved
// out of the derived column so the function times still decompose TotalTime.
//
// A flight that arrives logged as both PIC and dual stays so while the user
// receives instruction: PIC time then equals dual time (14 CFR
// §61.51(e)(1)(i)). Any other role clears the declaration.
func calculatePICDual(flight *models.Flight, role userPilotRole) {
	pic, dual := flight.PICTime, flight.DualTime
	defer func() {
		if flight.PICTimeOverride {
			flight.PICTime = pic
		}
		if flight.DualTimeOverride {
			flight.DualTime = dual
		}
	}()
	switch role {
	case roleDualReceiving:
		picWhileDual := flight.IsPICWhileDual()
		flight.IsPIC = picWhileDual
		flight.IsDual = true
		flight.DualTime = derivedFunctionMinutes(flight)
		flight.PICTime = 0
		if picWhileDual {
			flight.PICTime = flight.DualTime
		}
	case roleSIC:
		flight.IsPIC = false
		flight.IsDual = false
		flight.PICTime = 0
		flight.DualTime = 0
	default:
		// rolePIC and roleDualGiving — user is PIC.
		flight.IsPIC = true
		flight.IsDual = false
		flight.PICTime = derivedFunctionMinutes(flight)
		flight.DualTime = 0
	}
}

// calculateNightTime computes night time from the flight's off-block /
// on-block times and the civil twilight boundaries at the departure airport.
// Per ICAO / EASA, night is the period between the end of evening civil
// twilight and the beginning of morning civil twilight. Block times are used
// exclusively (not takeoff/landing times).
func calculateNightTime(flight *models.Flight) {
	dep := normalizeICAO(flight.DepartureICAO)
	if dep == "" {
		return
	}

	depAP := airports.Lookup(dep)
	if depAP == nil {
		return
	}

	in := instantsOf(flight)
	if in.offBlock.IsZero() || in.onBlock.IsZero() {
		return
	}
	depTime, arrTime := in.offBlock, in.onBlock

	totalMinutes := arrTime.Sub(depTime).Minutes()
	if totalMinutes <= 0 {
		flight.NightTime = 0
		return
	}

	daylight := solar.DaylightBetween(depTime, arrTime, depAP.Latitude, depAP.Longitude)
	nightMinutes := 0
	for current := depTime; current.Before(arrTime); current = current.Add(time.Minute) {
		if daylight.IsNight(current) {
			nightMinutes++
		}
	}

	if nightMinutes > flight.TotalTime {
		nightMinutes = flight.TotalTime
	}
	flight.NightTime = nightMinutes
}

// calculateSoloTime sets solo time when the user is PIC and the sole
// occupant of the aircraft (FCL.050 / FOCA GM/INFO §1.6: solo flight time
// means flight time during which the pilot is the sole occupant). Any crew
// member other than the user themselves — passenger, co-pilot, safety
// pilot — means the flight is not solo, as does any declared PICUS, SPIC,
// examiner or relief time (each implies another pilot on board).
func calculateSoloTime(flight *models.Flight, userName string) {
	if !flight.IsPIC || flight.IsDual || flight.PICTime == 0 || flight.DualTime > 0 {
		flight.SoloTime = 0
		return
	}
	if flight.PICUSTime > 0 || flight.SPICTime > 0 || flight.ExaminerTime > 0 || flight.ReliefTime > 0 {
		flight.SoloTime = 0
		return
	}
	for _, m := range flight.CrewMembers {
		if userName == "" || !flightrules.MatchesUser(m.Name, userName) {
			flight.SoloTime = 0
			return
		}
	}
	flight.SoloTime = min(flight.TotalTime, flight.PICTime)
}

func calculateCrossCountryTime(flight *models.Flight) {
	dep := normalizeICAO(flight.DepartureICAO)
	arr := normalizeICAO(flight.ArrivalICAO)
	if dep != "" && arr != "" && dep != arr {
		flight.CrossCountryTime = flight.TotalTime
	} else {
		flight.CrossCountryTime = 0
	}
}

func calculateDistance(flight *models.Flight) {
	dep := normalizeICAO(flight.DepartureICAO)
	arr := normalizeICAO(flight.ArrivalICAO)
	if dep == "" || arr == "" {
		flight.Distance = 0
		return
	}
	depAP := airports.Lookup(dep)
	arrAP := airports.Lookup(arr)
	if depAP == nil || arrAP == nil {
		flight.Distance = 0
		return
	}
	flight.Distance = haversineNM(depAP.Latitude, depAP.Longitude, arrAP.Latitude, arrAP.Longitude)
}

func calculateTakeoffSplit(flight *models.Flight) {
	// One takeoff per landing.
	total := flight.AllLandings
	flight.TakeoffsDay = total
	flight.TakeoffsNight = 0
	if total == 0 {
		return
	}

	dep := normalizeICAO(flight.DepartureICAO)
	if dep == "" {
		return
	}

	depAP := airports.Lookup(dep)
	if depAP == nil {
		return
	}

	depTime := instantsOf(flight).takeoffAt()
	if depTime.IsZero() {
		return
	}

	if solar.IsNight(depTime, depAP.Latitude, depAP.Longitude) {
		flight.TakeoffsNight = total
		flight.TakeoffsDay = 0
	} else {
		flight.TakeoffsDay = total
		flight.TakeoffsNight = 0
	}
}

func calculateLandingSplit(flight *models.Flight) {
	total := flight.AllLandings
	if total == 0 {
		total = flight.LandingsDay + flight.LandingsNight
	}
	if total == 0 {
		flight.LandingsDay = 0
		flight.LandingsNight = 0
		return
	}

	var arrAP *airports.AirportInfo
	if arr := normalizeICAO(flight.ArrivalICAO); arr != "" {
		arrAP = airports.Lookup(arr)
	}
	arrTime := instantsOf(flight).landingAt()
	if arrAP == nil || arrTime.IsZero() {
		// Unknown airport or time: all landings by day
		flight.LandingsDay = total
		flight.LandingsNight = 0
		return
	}

	if solar.IsNight(arrTime, arrAP.Latitude, arrAP.Longitude) {
		flight.LandingsNight = total
		flight.LandingsDay = 0
	} else {
		flight.LandingsDay = total
		flight.LandingsNight = 0
	}
}

func haversineNM(lat1, lon1, lat2, lon2 float64) float64 {
	const earthRadiusNM = 3440.065
	dLat := degToRad(lat2 - lat1)
	dLon := degToRad(lon2 - lon1)
	a := math.Sin(dLat/2)*math.Sin(dLat/2) +
		math.Cos(degToRad(lat1))*math.Cos(degToRad(lat2))*
			math.Sin(dLon/2)*math.Sin(dLon/2)
	c := 2 * math.Atan2(math.Sqrt(a), math.Sqrt(1-a))
	return math.Round(earthRadiusNM*c*10) / 10
}

func degToRad(d float64) float64 {
	return d * math.Pi / 180.0
}

func normalizeICAO(icao *string) string {
	if icao == nil {
		return ""
	}
	return strings.ToUpper(strings.TrimSpace(*icao))
}

// flightInstants holds a flight's block, takeoff and landing times as UTC
// instants; a zero value marks a time that is absent or unparseable.
type flightInstants struct {
	offBlock time.Time
	takeoff  time.Time
	landing  time.Time
	onBlock  time.Time
}

// instantsOf places each time on flight.Date, and on the following day when
// it is earlier than the anchor: off-block, or takeoff without off-block.
func instantsOf(flight *models.Flight) flightInstants {
	in := flightInstants{
		offBlock: instantOn(flight.Date, flight.OffBlockTime),
		takeoff:  instantOn(flight.Date, flight.DepartureTime),
		landing:  instantOn(flight.Date, flight.ArrivalTime),
		onBlock:  instantOn(flight.Date, flight.OnBlockTime),
	}
	anchor := in.offBlock
	if anchor.IsZero() {
		anchor = in.takeoff
	}
	if anchor.IsZero() {
		return in
	}
	for _, t := range []*time.Time{&in.takeoff, &in.landing, &in.onBlock} {
		if !t.IsZero() && t.Before(anchor) {
			*t = t.Add(24 * time.Hour)
		}
	}
	return in
}

// OnBlockInstant returns the UTC instant of the flight's on-block time, rolled
// to the next day when it is earlier than off-block. ok is false when the
// flight has no parseable on-block time.
func OnBlockInstant(flight *models.Flight) (t time.Time, ok bool) {
	t = instantsOf(flight).onBlock
	return t, !t.IsZero()
}

// takeoffAt returns the takeoff instant, or off-block when takeoff is absent
// or outside the block window.
func (in flightInstants) takeoffAt() time.Time {
	return inBlockWindow(in.takeoff, in.offBlock, in.onBlock, in.offBlock)
}

// landingAt returns the landing instant, or on-block when landing is absent
// or outside the block window.
func (in flightInstants) landingAt() time.Time {
	return inBlockWindow(in.landing, in.offBlock, in.onBlock, in.onBlock)
}

// inBlockWindow returns t when it is set and inside [from, to], a zero bound
// being open; otherwise fallback.
func inBlockWindow(t, from, to, fallback time.Time) time.Time {
	if t.IsZero() || (!from.IsZero() && t.Before(from)) || (!to.IsZero() && t.After(to)) {
		return fallback
	}
	return t
}

// instantOn returns timeStr on date in UTC, or the zero time when timeStr is
// nil or unparseable.
func instantOn(date time.Time, timeStr *string) time.Time {
	if timeStr == nil {
		return time.Time{}
	}
	t, err := parseTimeOfDay(date, *timeStr)
	if err != nil {
		return time.Time{}
	}
	return t
}

func parseTimeOfDay(date time.Time, timeStr string) (time.Time, error) {
	t, err := time.Parse("15:04:05", timeStr)
	if err != nil {
		t, err = time.Parse("15:04", timeStr)
		if err != nil {
			return time.Time{}, err
		}
	}
	return time.Date(date.Year(), date.Month(), date.Day(), t.Hour(), t.Minute(), t.Second(), 0, time.UTC), nil
}

// calculateSICTime sets SIC (co-pilot) time when the user's resolved role is
// SIC — someone else is the designated PIC and the user occupies a co-pilot
// seat the operation provides (AMC1 FCL.050). A co-pilot time the pilot
// declared is left as entered; in every other case the time is zeroed.
// Declared PICUS/SPIC/relief minutes are carved out of the derived value, so
// a full-sector PICUS entry leaves zero co-pilot time.
func calculateSICTime(flight *models.Flight, role userPilotRole) {
	if role != roleSIC {
		flight.SICTime = 0
		return
	}
	if flight.SICTimeOverride {
		return
	}
	flight.SICTime = derivedFunctionMinutes(flight)
}

// calculateMultiPilotTime fills the multi-pilot column (EASA AMC1 FCL.050
// Col 10) when a two-pilot crew flies a multi-pilot aircraft: both the
// designated PIC and the co-pilot log the full flight time there. A value the
// pilot declared is left as entered (e.g. augmented-crew ops where each pilot
// logs a fraction of block time); anything else derivation wrote itself is
// zeroed when the operation is not multi-pilot.
func calculateMultiPilotTime(flight *models.Flight, role userPilotRole, aircraft *flightrules.AircraftFacts) {
	if flight.MultiPilotTimeOverride {
		return
	}
	if flightrules.IsMultiPilotOperation(flight, role, aircraft) {
		flight.MultiPilotTime = flight.TotalTime
		return
	}
	flight.MultiPilotTime = 0
}

// calculateDualGivenTime sets dual given time when the user is acting as
// instructor: a third-party Student is on board OR the user themselves is
// listed with the Instructor role. In all other cases the time is zeroed when
// crew context exists.
func calculateDualGivenTime(flight *models.Flight, role userPilotRole) {
	if role == roleDualGiving {
		flight.DualGivenTime = flight.TotalTime
		return
	}
	if len(flight.CrewMembers) > 0 {
		// We have crew context and the user is not the instructor → force 0.
		flight.DualGivenTime = 0
		return
	}
	// No crew at all — leave any manually entered value untouched.
}
