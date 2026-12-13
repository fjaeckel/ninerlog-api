package handlers

import (
	"encoding/csv"
	"fmt"
	"log/slog"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/fjaeckel/ninerlog-api/internal/airports"
	"github.com/fjaeckel/ninerlog-api/internal/api/generated"
	"github.com/fjaeckel/ninerlog-api/internal/models"
	"github.com/fjaeckel/ninerlog-api/internal/repository"
	"github.com/fjaeckel/ninerlog-api/internal/service/cloudbackup"
	"github.com/fjaeckel/ninerlog-api/internal/service/flightrules"
	"github.com/fjaeckel/ninerlog-api/pkg/duration"
	"github.com/gin-gonic/gin"
)

// flightChronoTime returns a comparable HH:MM:SS string for sorting flights
// within the same date. Prefers OffBlockTime (chocks-off) and falls back to
// DepartureTime (takeoff). Returns "" when neither is set so such flights
// sort before flights with a known time.
func flightChronoTime(f *models.Flight) string {
	if f.OffBlockTime != nil && *f.OffBlockTime != "" {
		return *f.OffBlockTime
	}
	if f.DepartureTime != nil && *f.DepartureTime != "" {
		return *f.DepartureTime
	}
	return ""
}

// sortFlightsChronological sorts flights ascending by Date, then by
// off-block / departure time. Falls back to flight ID for a stable order.
func sortFlightsChronological(flights []*models.Flight) {
	sort.SliceStable(flights, func(i, j int) bool {
		a, b := flights[i], flights[j]
		if !a.Date.Equal(b.Date) {
			return a.Date.Before(b.Date)
		}
		ta, tb := flightChronoTime(a), flightChronoTime(b)
		if ta != tb {
			return ta < tb
		}
		return a.ID.String() < b.ID.String()
	})
}

// csvFormulaLeaders are the characters that make Excel, LibreOffice Calc and
// Google Sheets treat a cell as a formula rather than text. A tab or carriage
// return can also lead into one once the sheet re-parses the cell.
const csvFormulaLeaders = "=+-@\t\r"

// neutralizeCSVCell defuses spreadsheet formula injection by prefixing a
// leading formula character with an apostrophe.
func neutralizeCSVCell(s string) string {
	if s == "" || !strings.ContainsRune(csvFormulaLeaders, rune(s[0])) {
		return s
	}
	return "'" + s
}

// csvWrite writes a record to the CSV writer, logging errors, passing every
// cell through neutralizeCSVCell.
func csvWrite(w *csv.Writer, record []string) {
	safe := make([]string, len(record))
	for i, field := range record {
		safe[i] = neutralizeCSVCell(field)
	}
	if err := w.Write(safe); err != nil {
		slog.Error("csv write error", "error", err)
	}
}

// exportPrefs holds user formatting preferences for export.
type exportPrefs struct {
	DateFormat       string // "DD.MM.YYYY", "MM/DD/YYYY", "YYYY-MM-DD"
	DecimalSeparator string // "comma" or "dot"
}

func (p exportPrefs) formatDate(t time.Time) string {
	switch p.DateFormat {
	case "MM/DD/YYYY":
		return t.Format("01/02/2006")
	case "YYYY-MM-DD":
		return t.Format("2006-01-02")
	default: // DD.MM.YYYY
		return t.Format("02.01.2006")
	}
}

func (p exportPrefs) formatDecimal(minutes int) string {
	s := duration.FormatDecimal(minutes)
	if p.DecimalSeparator == "comma" {
		return strings.Replace(s, ".", ",", 1)
	}
	return s
}

func (p exportPrefs) formatHobbs(value *int) string {
	s := models.FormatHobbsReading(value)
	if p.DecimalSeparator == "comma" {
		return strings.Replace(s, ".", ",", 1)
	}
	return s
}

// ExportFlightsCSV implements GET /exports/csv
func (h *APIHandler) ExportFlightsCSV(c *gin.Context, params generated.ExportFlightsCSVParams) {
	userID, ok := h.requireUserID(c)
	if !ok {
		return
	}

	opts := &repository.FlightQueryOptions{}
	if err := h.applyFlightFilters(c.Request.Context(), userID, flightFilterParams{
		StartDate:        params.StartDate,
		EndDate:          params.EndDate,
		AircraftReg:      params.AircraftReg,
		DepartureIcao:    params.DepartureIcao,
		ArrivalIcao:      params.ArrivalIcao,
		IsPic:            params.IsPic,
		IsDual:           params.IsDual,
		Search:           params.Search,
		Q:                params.Q,
		LogbookLicenseId: params.LogbookLicenseId,
	}, opts); err != nil {
		h.sendError(c, http.StatusBadRequest, "Invalid search query: "+err.Error())
		return
	}
	if params.SortBy != nil {
		opts.SortBy = string(*params.SortBy)
		opts.SortOrder = "desc"
		if params.SortOrder != nil {
			opts.SortOrder = string(*params.SortOrder)
		}
	}

	flights, err := h.flightService.ListFlights(c.Request.Context(), userID, opts)
	if err != nil {
		h.sendError(c, http.StatusInternalServerError, "Failed to retrieve flights")
		return
	}
	h.attachCrewMembers(c.Request.Context(), flights)
	if params.SortBy == nil {
		sortFlightsChronological(flights)
	}

	prefs := exportPrefs{DateFormat: "DD.MM.YYYY", DecimalSeparator: "dot"}
	userName := ""
	if user, err := h.authService.GetUserByID(c.Request.Context(), userID); err == nil && user != nil {
		if user.DateFormat != "" {
			prefs.DateFormat = user.DateFormat
		}
		if user.DecimalSeparator != "" {
			prefs.DecimalSeparator = user.DecimalSeparator
		}
		userName = user.Name
	}

	format := "standard"
	if params.Format != nil {
		format = string(*params.Format)
	}

	var marks *csvCorrections
	if format != "weblogbook" {
		marks, err = h.loadCSVCorrections(c.Request.Context(), userID, prefs)
		if err != nil {
			h.sendError(c, http.StatusInternalServerError, "Failed to retrieve logbook history")
			return
		}
	}

	c.Header("Content-Type", "text/csv")
	c.Header("Content-Disposition", fmt.Sprintf("attachment; filename=ninerlog_flights_%s.csv", time.Now().Format("2006-01-02")))

	w := csv.NewWriter(c.Writer)

	totals := params.Totals != nil && *params.Totals
	switch format {
	case "easa":
		writeEASACSVWith(w, flights, userName, marks)
		if totals {
			csvWrite(w, marks.totals(easaCSVTotals(flights)))
		}
	case "faa":
		writeFAACSVWith(w, flights, marks)
		if totals {
			csvWrite(w, marks.totals(faaCSVTotals(flights)))
		}
	case "weblogbook":
		writeWebLogbookCSV(w, flights, userName)
		if totals {
			csvWrite(w, webLogbookCSVTotals(flights))
		}
	default:
		writeStandardCSVWith(w, flights, prefs, marks)
		if totals {
			csvWrite(w, marks.totals(standardCSVTotals(flights, prefs)))
		}
	}

	w.Flush()
}

func writeStandardCSVWith(w *csv.Writer, flights []*models.Flight, prefs exportPrefs, marks *csvCorrections) {
	// Header row — compatible with ForeFlight import format
	headers := []string{
		"Date", "AircraftID", "AircraftType", "From", "To", "Route",
		"TimeOut", "TimeOff", "TimeOn", "TimeIn",
		"TotalTime", "PIC", "SIC", "Night", "Solo", "CrossCountry",
		"Distance", "DayTakeoffs", "DayLandingsFullStop",
		"NightTakeoffs", "NightLandingsFullStop", "AllLandings",
		"ActualInstrument", "SimulatedInstrument",
		"Holds", "ApproachesCount",
		"DualGiven", "DualReceived", "SimulatedFlight", "GroundTraining",
		"InstructorName", "InstructorComments",
		"FlightReview", "IPC",
		"IFRTime", "Remarks",
		"PICName", "MultiPilotTime", "FSTDType", "Endorsements",
		"PICUS", "SPIC", "ExaminerTime", "ReliefTime",
		"FlightTimeMethod", "HobbsStart", "HobbsEnd", "ManualTotalTime", "PICEntered", "DualEntered", "PICTimeOverride", "DualTimeOverride",
	}
	csvWrite(w, marks.header(headers))

	for _, f := range flights {
		row := []string{
			prefs.formatDate(f.Date),
			f.AircraftReg,
			f.AircraftType,
			safeStr(f.DepartureICAO),
			safeStr(f.ArrivalICAO),
			safeStr(f.Route),
			safeStr(f.OffBlockTime),
			safeStr(f.DepartureTime),
			safeStr(f.ArrivalTime),
			safeStr(f.OnBlockTime),
			prefs.formatDecimal(f.TotalTime),
			prefs.formatDecimal(f.PICTime),
			prefs.formatDecimal(f.SICTime),
			prefs.formatDecimal(f.NightTime),
			prefs.formatDecimal(f.SoloTime),
			prefs.formatDecimal(f.CrossCountryTime),
			fmt.Sprintf("%.1f", f.Distance),
			fmt.Sprintf("%d", f.TakeoffsDay),
			fmt.Sprintf("%d", f.LandingsDay),
			fmt.Sprintf("%d", f.TakeoffsNight),
			fmt.Sprintf("%d", f.LandingsNight),
			fmt.Sprintf("%d", f.AllLandings),
			prefs.formatDecimal(f.ActualInstrumentTime),
			prefs.formatDecimal(f.SimulatedInstrumentTime),
			fmt.Sprintf("%d", f.Holds),
			fmt.Sprintf("%d", f.ApproachesCount),
			prefs.formatDecimal(f.DualGivenTime),
			prefs.formatDecimal(f.DualTime),
			prefs.formatDecimal(f.SimulatedFlightTime),
			prefs.formatDecimal(f.GroundTrainingTime),
			safeStr(f.InstructorName),
			safeStr(f.InstructorComments),
			fmt.Sprintf("%t", f.IsFlightReview),
			fmt.Sprintf("%t", f.IsIPC),
			prefs.formatDecimal(f.IFRTime),
			safeStr(f.Remarks),
			safeStr(f.PICName),
			prefs.formatDecimal(f.MultiPilotTime),
			safeStr(f.FSTDType),
			safeStr(f.Endorsements),
			prefs.formatDecimal(f.PICUSTime),
			prefs.formatDecimal(f.SPICTime),
			prefs.formatDecimal(f.ExaminerTime),
			prefs.formatDecimal(f.ReliefTime),
			models.EffectiveFlightTimeMethod(f.FlightTimeMethod),
			prefs.formatHobbs(f.HobbsStartTenths),
			prefs.formatHobbs(f.HobbsEndTenths),
			optionalExactDuration(f.ManualTotalTime),
			exactDuration(f.PICTime), exactDuration(f.DualTime),
			strconv.FormatBool(f.PICTimeOverride), strconv.FormatBool(f.DualTimeOverride),
		}
		csvWrite(w, marks.row(row, f))
	}
}

func writeEASACSVWith(w *csv.Writer, flights []*models.Flight, userName string, marks *csvCorrections) {
	// EASA AMC1 FCL.050 columns (24 cols)
	headers := []string{
		"Date", "Dep Place", "Dep Time", "Arr Place", "Arr Time",
		"A/C Type", "A/C Reg",
		"SP-SE", "SP-ME", "Multi-Pilot",
		"Total Time",
		"PIC Name",
		"Ldg Day", "Ldg Night",
		"Night", "IFR",
		"PIC", "Co-Pilot", "Dual", "Instructor",
		"FSTD Date", "FSTD Type", "FSTD Time",
		"Remarks & Endorsements",
	}
	csvWrite(w, marks.header(headers))

	for _, f := range flights {
		// SP-SE / SP-ME / MP without the fleet's aircraft class.
		spSE, spME, mp := flightrules.RowTimes(f, "")
		fstdDate, fstdType, fstdTime := flightrules.FSTDFields(f, "02.01.2006", fmtDec)

		row := []string{
			f.Date.Format("02.01.2006"),
			exportPlace(f.DepartureICAO), fmtTime(f.OffBlockTime),
			exportPlace(f.ArrivalICAO), fmtTime(f.OnBlockTime),
			f.AircraftType, f.AircraftReg,
			fmtDec(max(spSE, 0)), fmtDec(max(spME, 0)), fmtDec(max(mp, 0)),
			fmtDec(f.TotalTime),
			flightrules.DisplayPICName(f, userName),
			fmt.Sprintf("%d", f.LandingsDay), fmt.Sprintf("%d", f.LandingsNight),
			fmtDec(f.NightTime), fmtDec(flightrules.EffectiveIFRTime(f)),
			fmtDec(flightrules.PICColumnTime(f)), fmtDec(flightrules.CoPilotColumnTime(f)), fmtDec(f.DualTime), fmtDec(f.DualGivenTime),
			fstdDate, fstdType, fstdTime,
			flightrules.CombinedRemarks(f),
		}
		csvWrite(w, marks.row(row, f))
	}
}

func writeFAACSVWith(w *csv.Writer, flights []*models.Flight, marks *csvCorrections) {
	// FAA standard logbook columns (ASA/Jeppesen layout)
	headers := []string{
		"Date", "A/C Type", "A/C Ident", "From", "To",
		"Solo", "PIC", "SIC", "Dual Rcvd", "Instr Given",
		"Actual Inst", "Sim Inst", "XC", "Night",
		"Day Ldg", "Night Ldg",
		"Approaches", "Holds",
		"Total",
		"Remarks/Endorsements",
	}
	csvWrite(w, marks.header(headers))

	for _, f := range flights {
		row := []string{
			f.Date.Format("01/02/2006"),
			f.AircraftType, f.AircraftReg,
			exportPlace(f.DepartureICAO), exportPlace(f.ArrivalICAO),
			duration.FormatDecimal(f.SoloTime),
			duration.FormatDecimal(f.PICTime),
			duration.FormatDecimal(flightrules.FAASICColumnTime(f)),
			duration.FormatDecimal(flightrules.FAADualColumnTime(f)),
			duration.FormatDecimal(f.DualGivenTime),
			duration.FormatDecimal(f.ActualInstrumentTime),
			duration.FormatDecimal(f.SimulatedInstrumentTime),
			duration.FormatDecimal(f.CrossCountryTime),
			duration.FormatDecimal(f.NightTime),
			fmt.Sprintf("%d", f.LandingsDay),
			fmt.Sprintf("%d", f.LandingsNight),
			fmt.Sprintf("%d", f.ApproachesCount),
			fmt.Sprintf("%d", f.Holds),
			duration.FormatDecimal(f.TotalTime),
			flightrules.CombinedRemarks(f, flightrules.FlagIPC, flightrules.FlagFlightReview),
		}
		csvWrite(w, marks.row(row, f))
	}
}

// exportPlace returns a stored departure/arrival location as written in an
// export: the airport name for an OurAirports local identifier.
func exportPlace(s *string) string {
	if s == nil {
		return ""
	}
	return airports.DisplayName(*s)
}

// BackupPayloadBuilder composes the services that make up a backup payload.
// GET /users/me/data and every cloud backup run share it, so the two can never
// carry different sets of a user's data.
func (h *APIHandler) BackupPayloadBuilder() *cloudbackup.DefaultJSONBuilder {
	return &cloudbackup.DefaultJSONBuilder{
		Flights:        h.flightService,
		Aircraft:       h.aircraftService,
		Licenses:       h.licenseService,
		Credentials:    h.credentialService,
		ClassRating:    h.classRatingService,
		Contacts:       h.contactService,
		CustomCurrency: h.customCurrencyService,
		CustomReports:  h.customReportService,
		Notifications:  h.notificationService,
		Logbook:        h.logbookService,
		AttachCrew:     h.AttachCrewMembers,
		Privileges:     h.licencePrivilegeService,
	}
}

func optionalExactDuration(minutes *int) string {
	if minutes == nil {
		return ""
	}
	return fmtDec(*minutes)
}

func exactDuration(minutes int) string { return fmt.Sprintf("%d:%02d", minutes/60, minutes%60) }

// standardRecordedDuration encodes decimal hours to minute-roundtrip precision.
func standardRecordedDuration(minutes int, prefs exportPrefs) string {
	precision := 4
	if minutes%6 == 0 {
		precision = 1
	}
	value := strconv.FormatFloat(float64(minutes)/60, 'f', precision, 64)
	if prefs.DecimalSeparator == "comma" {
		value = strings.Replace(value, ".", ",", 1)
	}
	return value
}
