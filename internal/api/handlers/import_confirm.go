package handlers

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/fjaeckel/ninerlog-api/internal/api/generated"
	"github.com/fjaeckel/ninerlog-api/internal/models"
	"github.com/fjaeckel/ninerlog-api/internal/repository"
	"github.com/fjaeckel/ninerlog-api/internal/service"
	"github.com/fjaeckel/ninerlog-api/internal/service/flightcalc"
	"github.com/fjaeckel/ninerlog-api/internal/service/importtemplate"
	"github.com/fjaeckel/ninerlog-api/pkg/registration"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"
)

// ConfirmImport implements POST /imports/confirm
func (h *APIHandler) ConfirmImport(c *gin.Context) {
	userID, ok := h.requireUserID(c)
	if !ok {
		return
	}

	var req generated.ConfirmImportJSONRequestBody
	if err := c.ShouldBindJSON(&req); err != nil {
		h.sendError(c, http.StatusBadRequest, "Invalid request body")
		return
	}

	session := lookupSession(req.UploadToken, userID)
	if session == nil {
		h.sendError(c, http.StatusNotFound, "Upload session not found or expired")
		return
	}
	ctx := c.Request.Context()

	selectedSet := make(map[int]bool)
	importAll := req.SelectedRows == nil || len(*req.SelectedRows) == 0
	if !importAll {
		for _, idx := range *req.SelectedRows {
			selectedSet[idx] = true
		}
	}
	isSelected := func(rowIdx int) bool { return importAll || selectedSet[rowIdx] }
	includeDups := req.IncludeDuplicates != nil && *req.IncludeDuplicates

	userName := ""
	if user, err := h.authService.GetUserByID(ctx, userID); err == nil && user != nil {
		userName = user.Name
	}

	existingFlights, _ := h.flightService.ListFlights(ctx, userID, nil)

	mappingLookup := confirmMappings(session)
	auxColumns := sessionAuxColumns(session)
	resolveDurationFormats(mappingLookup, auxColumns, session.rows)
	multiPilotRegs := collectMultiPilotRegistrations(session.rows, mappingLookup, auxColumns, isSelected)
	aircraftAttrs := collectAircraftAttributesFromRows(session.rows, mappingLookup, isSelected)

	aircraftCreated := h.createAircraftTableEntries(ctx, userID, session.aircraft, multiPilotRegs, aircraftAttrs)

	var importedIDs []openapi_types.UUID
	var importErrors []importRowError
	rowError := func(rowIdx int, field, message string) {
		importErrors = append(importErrors, importRowError{Field: field, Message: message, RowIndex: rowIdx})
	}
	imported, skipped, errored, dups := 0, 0, 0, 0
	// One linker for the whole import; it caches name lookups across flights.
	crewLinker := h.contactService.NewCrewLinker(userID)

	// Type lookup from the fleet including the Aircraft Table entries above.
	aircraftTypes := h.newImportTypeLookup(c, userID)

	// Selected rows that are not simulator sessions.
	isAircraftRow := func(rowIdx int) bool {
		return isSelected(rowIdx) && !importedSessionRow(session.rows[rowIdx-1], mappingLookup)
	}
	aircraftCreated += h.createRowAircraft(ctx, userID,
		collectAircraftFromRows(session.rows, mappingLookup, isAircraftRow),
		aircraftTypes, multiPilotRegs, aircraftAttrs)

	// Fleet facts, including the aircraft created above.
	fleet := h.aircraftService.AircraftFactsIndexFor(ctx, userID)

	var strictState *service.StrictState
	if h.logbookService != nil {
		state, err := h.logbookService.LoadState(ctx, userID)
		if err != nil {
			slog.Error("import: failed to load logbook state", "user_id", userID, "error", err)
			h.sendError(c, http.StatusInternalServerError, "Failed to import flights")
			return
		}
		strictState = state
	}

	for i, row := range session.rows {
		rowIdx := i + 1
		if !isSelected(rowIdx) {
			skipped++
			continue
		}

		flight, extras, errs := mapImportRow(row, mappingLookup, auxColumns, aircraftTypes)
		if len(errs) > 0 {
			for _, e := range errs {
				rowError(rowIdx, e.field, e.message)
			}
			errored++
			continue
		}

		if !includeDups && findDuplicate(flight, existingFlights) != nil {
			dups++
			skipped++
			continue
		}

		newFlight := buildImportedFlight(userID, flight, extras)
		facts := fleet.For(newFlight.AircraftReg, newFlight.Date)
		flightcalc.ApplyAutoCalculations(&newFlight, userName, facts)

		if strictState != nil {
			var exceeds *service.OverrideExceedsError
			if err := h.logbookService.CheckDownwardOverridesWith(strictState, nil, &newFlight, userName, facts); errors.As(err, &exceeds) {
				for _, field := range exceeds.Fields {
					rowError(rowIdx, field, overrideRowMessage)
				}
				errored++
				continue
			}
		}

		crewSaved, err := h.createImportedFlight(ctx, &newFlight, crewLinker)
		if err != nil {
			rowError(rowIdx, "flight", fmt.Sprintf("Failed to import flight: %s", err.Error()))
			errored++
			continue
		}
		if !crewSaved {
			rowError(rowIdx, "crewMembers", "Flight imported, but its crew members could not be saved")
		}

		importedIDs = append(importedIDs, openapi_types.UUID(newFlight.ID))
		imported++
	}

	// A crew-save error on an imported flight makes the import partial.
	var status generated.ImportStatus
	switch {
	case errored == 0 && len(importErrors) == 0:
		status = "completed"
	case imported > 0:
		status = "partial"
	default:
		status = "failed"
	}

	// A failed history write is logged, not returned.
	importID := uuid.New()
	errorsJSON, _ := json.Marshal(importErrors)
	mappingsJSON, _ := json.Marshal(mappingLookup)
	if err := h.flightImportRepo.Create(ctx, &models.FlightImport{
		ID:                importID,
		UserID:            userID,
		FileName:          session.fileName,
		Format:            string(session.format),
		Status:            string(status),
		TotalRows:         len(session.rows),
		ImportedCount:     imported,
		SkippedCount:      skipped,
		ErrorCount:        errored,
		DuplicateCount:    dups,
		ImportedFlightIDs: uuidSliceToStringArray(importedIDs),
		Errors:            errorsJSON,
		ColumnMappings:    mappingsJSON,
	}); err != nil {
		slog.Warn("import: failed to save import history record", "importId", importID, "error", err)
	}

	deleteSession(req.UploadToken)

	result := generated.ImportResult{
		Id:              openapi_types.UUID(importID),
		UserId:          openapi_types.UUID(userID),
		FileName:        session.fileName,
		Format:          session.format,
		Status:          status,
		TotalRows:       len(session.rows),
		ImportedCount:   imported,
		SkippedCount:    skipped,
		ErrorCount:      errored,
		DuplicateCount:  dups,
		ContactsCreated: ptrInt(crewLinker.Created()),
		AircraftCreated: &aircraftCreated,
		CreatedAt:       time.Now(),
	}
	if len(importErrors) > 0 {
		result.Errors = &importErrors
	}
	if len(importedIDs) > 0 {
		result.ImportedFlightIds = &importedIDs
	}
	c.JSON(http.StatusCreated, result)
}

// importRowError is one row error of an import result.
type importRowError = struct {
	Field    string  `json:"field"`
	Message  string  `json:"message"`
	RawValue *string `json:"rawValue,omitempty"`
	RowIndex int     `json:"rowIndex"`
}

// confirmMappings returns the session's preview mappings by source column, or
// the upload-time template's suggested mappings when none were stored.
func confirmMappings(session *uploadSession) map[string]generated.ImportColumnMapping {
	if len(session.mappings) > 0 {
		return mappingsByColumn(session.mappings)
	}
	tpl := importtemplate.ByID(string(session.format))
	return mappingsByColumn(toGeneratedMappings(importtemplate.Suggest(tpl, session.columns)))
}

// createAircraftTableEntries creates a fleet entry for each ForeFlight
// Aircraft Table row not yet in the fleet and returns how many it created.
func (h *APIHandler) createAircraftTableEntries(ctx context.Context, userID uuid.UUID, table []map[string]string, multiPilotRegs map[string]bool, attrs map[string]importedAircraftAttrs) int {
	if len(table) == 0 {
		return 0
	}
	existingAircraft, _ := h.aircraftService.ListAircraft(ctx, userID)
	existingRegs := make(map[string]bool)
	for _, a := range existingAircraft {
		existingRegs[registration.Canonical(a.Registration)] = true
	}
	created := 0
	for _, acRow := range table {
		reg := registration.Canonical(acRow["AircraftID"])
		if reg == "" || existingRegs[reg] {
			continue
		}
		typeCode := cmp.Or(strings.ToUpper(strings.TrimSpace(acRow["TypeCode"])), reg)
		newAircraft := &models.Aircraft{
			UserID:        userID,
			Registration:  reg,
			Type:          typeCode,
			Make:          cmp.Or(strings.TrimSpace(acRow["Make"]), typeCode),
			Model:         cmp.Or(strings.TrimSpace(acRow["Model"]), typeCode),
			IsActive:      true,
			AircraftClass: foreFlightAircraftClass(acRow["Class"], acRow["EngineType"]),
			IsMultiPilot:  multiPilotRegs[reg],
		}
		attrs[reg].applyTo(newAircraft)
		if err := h.aircraftService.CreateAircraft(ctx, newAircraft); err == nil {
			created++
		}
		existingRegs[reg] = true
	}
	return created
}

// createRowAircraft creates a fleet entry, with make and model seeded from the
// type code, for each registration in regs not yet known to aircraftTypes,
// records it there, and returns how many it created. A failed create is skipped.
func (h *APIHandler) createRowAircraft(ctx context.Context, userID uuid.UUID, regs map[string]string, aircraftTypes *importTypeLookup, multiPilotRegs map[string]bool, attrs map[string]importedAircraftAttrs) int {
	created := 0
	for reg, typeCode := range regs {
		if aircraftTypes.has(reg) {
			continue
		}
		typeCode = cmp.Or(typeCode, reg)
		newAircraft := &models.Aircraft{
			UserID:       userID,
			Registration: reg,
			Type:         typeCode,
			Make:         typeCode,
			Model:        typeCode,
			IsActive:     true,
			IsMultiPilot: multiPilotRegs[reg],
		}
		attrs[reg].applyTo(newAircraft)
		if err := h.aircraftService.CreateAircraft(ctx, newAircraft); err != nil {
			continue
		}
		created++
		aircraftTypes.extra[reg] = typeCode
	}
	return created
}

// createImportedFlight stores f, linking its crew to contacts through linker.
// When only the crew write fails, f is stored without crew and crewSaved is false.
func (h *APIHandler) createImportedFlight(ctx context.Context, f *models.Flight, linker *service.CrewLinker) (crewSaved bool, err error) {
	opts := service.FlightWriteOptions{}
	if len(f.CrewMembers) > 0 {
		opts.Crew = &f.CrewMembers
		opts.BeforeWrite = func(ctx context.Context, repos repository.TxRepos) error {
			return linker.LinkIn(ctx, repos.Contacts(), f.CrewMembers)
		}
	}
	err = h.flightService.CreateFlightWith(ctx, f, opts)
	if err == nil {
		linker.Confirm()
	} else {
		linker.Discard()
	}
	if err == nil || opts.Crew == nil || !errors.Is(err, repository.ErrCrewWrite) {
		return true, err
	}
	crewErr := err
	if retryErr := h.flightService.CreateFlightWith(ctx, f, service.FlightWriteOptions{}); retryErr != nil {
		return true, retryErr
	}
	slog.Warn("import: failed to save crew members", "flightId", f.ID, "error", crewErr)
	return false, nil
}

// importTypeLookup resolves a registration and flight date to an aircraft
// type: the fleet entry valid on that date first, then registrations seeded
// during the import.
type importTypeLookup struct {
	fleet service.FleetIndex
	extra map[string]string
}

// newImportTypeLookup builds the type lookup from the user's current fleet.
func (h *APIHandler) newImportTypeLookup(c *gin.Context, userID uuid.UUID) *importTypeLookup {
	l := &importTypeLookup{extra: make(map[string]string)}
	if fleet, err := h.aircraftService.ListAircraft(c.Request.Context(), userID); err == nil {
		l.fleet = service.NewFleetIndex(fleet)
	}
	return l
}

// has reports whether reg is in the fleet or was seeded during the import.
func (l *importTypeLookup) has(reg string) bool {
	if l == nil {
		return false
	}
	_, seeded := l.extra[registration.Canonical(reg)]
	return seeded || l.fleet.Has(reg)
}

// typeFor returns the aircraft type for reg on date, or "".
func (l *importTypeLookup) typeFor(reg string, date time.Time) string {
	if l == nil {
		return ""
	}
	if a := l.fleet.Resolve(reg, date); a != nil {
		return a.Type
	}
	return l.extra[registration.Canonical(reg)]
}

// buildImportedFlight converts a mapped import row into the flight model the
// confirm step auto-calculates and stores. File-declared night, cross-country,
// SIC and multi-pilot time, and a day/night landing or takeoff split, are set
// with their override flags.
func buildImportedFlight(userID uuid.UUID, flight generated.FlightCreate, extras importRowExtras) models.Flight {
	offBlock := safeStr(flight.OffBlockTime)
	onBlock := safeStr(flight.OnBlockTime)

	totalTime := importedTotalTime(flight)

	flightDate, _ := time.Parse("2006-01-02", flight.Date.String())

	depTime := flight.DepartureTime
	arrTime := flight.ArrivalTime
	departureIcao := safeStr(flight.DepartureIcao)
	arrivalIcao := safeStr(flight.ArrivalIcao)

	newFlight := models.Flight{
		UserID:                  userID,
		Date:                    flightDate,
		AircraftReg:             safeStr(flight.AircraftReg),
		AircraftType:            flight.AircraftType,
		DepartureICAO:           &departureIcao,
		ArrivalICAO:             &arrivalIcao,
		TotalTime:               totalTime,
		IFRTime:                 getIntOrDefault(flight.IfrTime, 0),
		AllLandings:             getIntOrDefault(flight.Landings, 0),
		ActualInstrumentTime:    getIntOrDefault(flight.ActualInstrumentTime, 0),
		SimulatedInstrumentTime: getIntOrDefault(flight.SimulatedInstrumentTime, 0),
		IsSimulator:             isSimulatorCreate(&flight),
	}
	if flight.Holds != nil {
		newFlight.Holds = *flight.Holds
	}
	if flight.ApproachesCount != nil {
		newFlight.ApproachesCount = *flight.ApproachesCount
	}
	if flight.Approaches != nil {
		for _, a := range *flight.Approaches {
			entry := models.ApproachEntry{Type: string(a.Type)}
			if a.Airport != nil {
				ap := *a.Airport
				entry.Airport = &ap
			}
			if a.Runway != nil {
				rw := *a.Runway
				entry.Runway = &rw
			}
			newFlight.Approaches = append(newFlight.Approaches, entry)
		}
	}
	if flight.IsIpc != nil {
		newFlight.IsIPC = *flight.IsIpc
	}
	if flight.IsFlightReview != nil {
		newFlight.IsFlightReview = *flight.IsFlightReview
	}
	declarePICWhileDual(&newFlight, flight.IsPic)
	if flight.Route != nil {
		newFlight.Route = flight.Route
	}
	if offBlock != "" {
		newFlight.OffBlockTime = &offBlock
	}
	if onBlock != "" {
		newFlight.OnBlockTime = &onBlock
	}
	if depTime != nil && *depTime != "" {
		newFlight.DepartureTime = depTime
	}
	if arrTime != nil && *arrTime != "" {
		newFlight.ArrivalTime = arrTime
	}
	if flight.Remarks != nil {
		newFlight.Remarks = flight.Remarks
	}
	if flight.InstructorName != nil {
		newFlight.InstructorName = flight.InstructorName
	}
	if flight.InstructorComments != nil {
		newFlight.InstructorComments = flight.InstructorComments
	}
	newFlight.DualGivenTime = getIntOrDefault(flight.DualGivenTime, 0)
	// An imported night or cross-country value is stored as an override,
	// capped at block time.
	if flight.NightTime != nil {
		newFlight.NightTime = min(*flight.NightTime, totalTime)
		newFlight.NightTimeOverride = true
	}
	if flight.CrossCountryTime != nil {
		newFlight.CrossCountryTime = min(*flight.CrossCountryTime, totalTime)
		newFlight.CrossCountryTimeOverride = true
	}
	// On a flight, a positive imported SIC or multi-pilot value is stored as an
	// override, capped at block time; a self-listed SIC declares the whole block.
	if !newFlight.IsSimulator {
		if sic := getIntOrDefault(flight.SicTime, 0); sic > 0 {
			newFlight.SICTime = min(sic, totalTime)
			newFlight.SICTimeOverride = true
		} else if extras.selfSIC && totalTime > 0 {
			newFlight.SICTime = totalTime
			newFlight.SICTimeOverride = true
		}
		if mp := getIntOrDefault(flight.MultiPilotTime, 0); mp > 0 {
			newFlight.MultiPilotTime = min(mp, totalTime)
			newFlight.MultiPilotTimeOverride = true
		}
	}
	// A non-zero day/night landing split is stored as an override; landings
	// counted only in the total column are added to the day landings.
	if extras.landingsDay != nil || extras.landingsNight != nil {
		day, night := getIntOrDefault(extras.landingsDay, 0), getIntOrDefault(extras.landingsNight, 0)
		if day+night > 0 {
			day += max(newFlight.AllLandings-day-night, 0)
			newFlight.LandingsDay, newFlight.LandingsNight = day, night
			newFlight.LandingsDayOverride, newFlight.LandingsNightOverride = true, true
		}
	}
	if flight.TakeoffsDay != nil || flight.TakeoffsNight != nil {
		day, night := getIntOrDefault(flight.TakeoffsDay, 0), getIntOrDefault(flight.TakeoffsNight, 0)
		if day+night > 0 {
			newFlight.TakeoffsDay, newFlight.TakeoffsNight = day, night
			newFlight.TakeoffsDayOverride, newFlight.TakeoffsNightOverride = true, true
		}
	}
	newFlight.FSTDType = flight.FstdType
	newFlight.SimulatedFlightTime = getIntOrDefault(flight.SimulatedFlightTime, 0)

	if flight.CrewMembers != nil {
		for _, cm := range *flight.CrewMembers {
			newFlight.CrewMembers = append(newFlight.CrewMembers, models.FlightCrewMember{
				Name: strings.TrimSpace(cm.Name),
				Role: models.CrewRole(cm.Role),
			})
		}
	}
	return newFlight
}

// collectMultiPilotRegistrations returns the canonical registrations of the
// selected rows that carry a positive multi-pilot time in an auxiliary column.
// isSelected receives 1-based row indices and may be nil to consider every row.
func collectMultiPilotRegistrations(rows []map[string]string, mappings map[string]generated.ImportColumnMapping, aux map[string]importtemplate.AuxField, isSelected func(rowIdx int) bool) map[string]bool {
	out := make(map[string]bool)
	hasMultiPilotColumn := false
	for _, field := range aux {
		hasMultiPilotColumn = hasMultiPilotColumn || field == importtemplate.AuxMultiPilotTime
	}
	if !hasMultiPilotColumn {
		return out
	}
	for i, row := range rows {
		if isSelected != nil && !isSelected(i+1) {
			continue
		}
		flight, _, _ := mapImportRow(row, mappings, aux, nil)
		if flight.MultiPilotTime == nil || *flight.MultiPilotTime <= 0 || isSimulatorCreate(&flight) {
			continue
		}
		if reg := registration.Canonical(safeStr(flight.AircraftReg)); reg != "" {
			out[reg] = true
		}
	}
	return out
}

// collectAircraftFromRows extracts the distinct aircraft the import file
// references, as a canonical registration → type-code map. The type is empty
// when the file has no aircraft-type column (or leaves the cell blank for every
// row of that registration); a registration seen with a type anywhere in the
// file keeps that type.
//
// isSelected receives 1-based row indices and may be nil to consider every row.
func collectAircraftFromRows(rows []map[string]string, mappings map[string]generated.ImportColumnMapping, isSelected func(rowIdx int) bool) map[string]string {
	var regCols, typeCols []string
	for col, m := range mappings {
		switch m.TargetField {
		case "aircraftReg":
			regCols = append(regCols, col)
		case "aircraftType":
			typeCols = append(typeCols, col)
		}
	}
	if len(regCols) == 0 {
		return nil
	}

	firstValue := func(row map[string]string, cols []string, normalize func(string) string) string {
		for _, col := range cols {
			if v := normalize(row[col]); v != "" {
				return v
			}
		}
		return ""
	}
	upper := func(v string) string { return strings.ToUpper(strings.TrimSpace(v)) }

	found := make(map[string]string)
	for i, row := range rows {
		if isSelected != nil && !isSelected(i+1) {
			continue
		}
		reg := firstValue(row, regCols, registration.Canonical)
		if reg == "" {
			continue
		}
		typeCode := firstValue(row, typeCols, upper)
		if existing, seen := found[reg]; !seen || (existing == "" && typeCode != "") {
			found[reg] = typeCode
		}
	}
	return found
}

func findDuplicate(flight generated.FlightCreate, existing []*models.Flight) *openapi_types.UUID {
	for _, e := range existing {
		if e.Date.Format("2006-01-02") != flight.Date.String() {
			continue
		}
		if sim := isSimulatorCreate(&flight); sim != e.IsSimulator {
			continue
		} else if sim {
			diff := e.SimulatedFlightTime - getIntOrDefault(flight.SimulatedFlightTime, 0)
			if strings.EqualFold(safeStr(e.FSTDType), safeStr(flight.FstdType)) && max(diff, -diff) <= 6 {
				id := openapi_types.UUID(e.ID)
				return &id
			}
			continue
		}
		if !strings.EqualFold(e.AircraftReg, safeStr(flight.AircraftReg)) {
			continue
		}
		dep, arr := safeStr(flight.DepartureIcao), safeStr(flight.ArrivalIcao)
		depMatch := (e.DepartureICAO != nil && strings.EqualFold(*e.DepartureICAO, dep)) ||
			(e.DepartureICAO == nil && dep == "")
		arrMatch := (e.ArrivalICAO != nil && strings.EqualFold(*e.ArrivalICAO, arr)) ||
			(e.ArrivalICAO == nil && arr == "")
		if !depMatch || !arrMatch {
			continue
		}
		// Total time within ±6 minutes tolerance
		diff := e.TotalTime - importedTotalTime(flight)
		if diff < 0 {
			diff = -diff
		}
		if diff <= 6 {
			id := openapi_types.UUID(e.ID)
			return &id
		}
	}
	return nil
}

func uuidSliceToStringArray(ids []openapi_types.UUID) string {
	if len(ids) == 0 {
		return "{}"
	}
	parts := make([]string, len(ids))
	for i, id := range ids {
		parts[i] = uuid.UUID(id).String()
	}
	return "{" + strings.Join(parts, ",") + "}"
}

// overrideRowMessage is the row error of an override above the calculated value.
const overrideRowMessage = "A manual override may only reduce the calculated value"
