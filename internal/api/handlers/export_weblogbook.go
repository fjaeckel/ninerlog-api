package handlers

import (
	"encoding/csv"
	"fmt"
	"strings"

	"github.com/fjaeckel/ninerlog-api/internal/models"
	"github.com/fjaeckel/ninerlog-api/internal/service/flightrules"
)

// webLogbookHeaders is the header row of vsimakhin/web-logbook's logbook CSV export
// (vsimakhin/web-logbook, app/ui/src/components/UIElements/CSVExportButton.jsx).
var webLogbookHeaders = []string{
	"Date",
	"Departure Place", "Departure Time",
	"Arrival Place", "Arrival Time",
	"Aircraft Model", "Aircraft Reg",
	"Time SE", "Time ME", "Time MCC", "Time Total",
	"Landings Day", "Landings Night",
	"Time Night", "Time IFR", "Time PIC", "Time CoPilot", "Time Dual", "Time Instructor",
	"SIM Type", "SIM Time",
	"PIC Name", "Remarks", "Tags",
}

// webLogbookSelf is the PIC name vsimakhin/web-logbook uses for the logbook owner.
const webLogbookSelf = "Self"

// writeWebLogbookCSV writes flights in vsimakhin/web-logbook's CSV layout and storage
// formats: DD/MM/YYYY dates, HHMM block times, H:MM durations. Columns follow
// the EASA layout; FSTD sessions are written as simulator rows with only the
// date, SIM Type, SIM Time, remarks and tags filled.
func writeWebLogbookCSV(w *csv.Writer, flights []*models.Flight, userName string) {
	csvWrite(w, webLogbookHeaders)

	for _, f := range flights {
		dep, depTime, arr, arrTime := "", "", "", ""
		acType, acReg := "", ""
		spSE, spME, mp, total := "", "", "", ""
		ldgDay, ldgNight := "0", "0"
		night, ifr, pic, cop, dual, instr := "", "", "", "", "", ""
		picName := ""

		simType, simTime := "", ""
		if f.IsSimulator {
			simType = "FSTD"
			if f.FSTDType != nil && *f.FSTDType != "" {
				simType = *f.FSTDType
			}
			simTime = fmtDec(f.SimulatedFlightTime)
		} else {
			_, simType, simTime = flightrules.FSTDFields(f, "02/01/2006", fmtDec)

			dep = exportPlace(f.DepartureICAO)
			arr = exportPlace(f.ArrivalICAO)
			depTime = webLogbookClock(f.OffBlockTime)
			arrTime = webLogbookClock(f.OnBlockTime)
			acType, acReg = f.AircraftType, f.AircraftReg

			seMin, meMin, mpMin := flightrules.RowTimes(f, "")
			spSE, spME, mp = fmtDec(seMin), fmtDec(meMin), fmtDec(mpMin)
			total = fmtDec(f.TotalTime)

			ldgDay = fmt.Sprintf("%d", f.LandingsDay)
			ldgNight = fmt.Sprintf("%d", f.LandingsNight)

			night = fmtDec(f.NightTime)
			ifr = fmtDec(flightrules.EffectiveIFRTime(f))
			pic = fmtDec(flightrules.PICColumnTime(f))
			cop = fmtDec(flightrules.CoPilotColumnTime(f))
			dual = fmtDec(f.DualTime)
			instr = fmtDec(f.DualGivenTime)

			picName = flightrules.DisplayPICName(f, userName)
			if strings.EqualFold(strings.TrimSpace(picName), "self") {
				picName = webLogbookSelf
			}
		}

		remarks := flightrules.CombinedRemarks(f,
			flightrules.FlagIPC, flightrules.FlagFlightReview, flightrules.FlagProficiencyCheck)

		csvWrite(w, []string{
			f.Date.Format("02/01/2006"),
			dep, depTime,
			arr, arrTime,
			acType, acReg,
			spSE, spME, mp, total,
			ldgDay, ldgNight,
			night, ifr, pic, cop, dual, instr,
			simType, simTime,
			picName, remarks, webLogbookTags(f),
		})
	}
}

// webLogbookClock converts a stored "HH:MM[:SS]" clock time to vsimakhin/web-logbook's
// "HHMM" form.
func webLogbookClock(s *string) string {
	return strings.Replace(fmtTime(s), ":", "", 1)
}

// webLogbookTags returns the flight's check and passenger flags as vsimakhin/web-logbook
// tags, comma-separated.
func webLogbookTags(f *models.Flight) string {
	var tags []string
	add := func(active bool, tag string) {
		if active {
			tags = append(tags, tag)
		}
	}
	add(f.IsIPC, "IPC")
	add(f.IsFlightReview, "Flight Review")
	add(f.IsProficiencyCheck, "Proficiency Check")
	add(f.IsPassenger, "Passenger")
	return strings.Join(tags, ",")
}
