package handlers

import (
	"fmt"

	"github.com/fjaeckel/ninerlog-api/internal/models"
	"github.com/fjaeckel/ninerlog-api/internal/service"
	"github.com/fjaeckel/ninerlog-api/internal/service/flightrules"
	"github.com/gin-gonic/gin"
	"github.com/go-pdf/fpdf"
	"github.com/google/uuid"
)

// ─────────────────────────────────────────────────────────────────────────────
// EASA — AMC1 FCL.050 layouts
// ─────────────────────────────────────────────────────────────────────────────

// The spread layout splits the AMC1 FCL.050 columns across two facing pages.
// Each flight produces one row on the left page and one row on the right page;
// printed double-sided, the bound spread reproduces the paper logbook. The
// single layout condenses all columns onto one landscape page per batch.

const easaRegulation = "EASA Part-FCL · AMC1 FCL.050"

// Left page: cols 1–12
var easaLeftGroups = []colGroup{
	{"", 1}, {"DEPARTURE", 2}, {"ARRIVAL", 2}, {"AIRCRAFT", 2},
	{"SINGLE-PILOT", 2}, {"MULTI-PILOT", 1}, {"TOTAL TIME", 1}, {"NAME PIC", 1},
}
var easaLeftSub = []string{
	"DATE", "PLACE", "TIME", "PLACE", "TIME", "TYPE", "REG",
	"SE", "ME", "TIME", "", "",
}
var easaLeftBaseW = []float64{
	18, 18, 14, 18, 14, 22, 22, 14, 14, 14, 16, 86,
}
var easaLeftAlign = []string{
	"C", "C", "C", "C", "C", "C", "C", "C", "C", "C", "C", "L",
}

// Right page: date (for cross-reference) + cols 13–24
var easaRightGroups = []colGroup{
	{"", 1}, {"LANDINGS", 2}, {"OPERATIONAL CONDITION TIME", 2},
	{"PILOT FUNCTION TIME", 4}, {"FSTD SESSION", 3}, {"REMARKS AND ENDORSEMENTS", 1},
}
var easaRightSub = []string{
	"DATE", "DAY", "NIGHT", "NIGHT", "IFR",
	"PIC", "CO-PILOT", "DUAL", "INSTRUCTOR",
	"DATE", "TYPE", "TIME", "",
}
var easaRightBaseW = []float64{
	18, 12, 12, 16, 16, 16, 16, 16, 16, 14, 20, 14, 82,
}
var easaRightAlign = []string{
	"C", "C", "C", "C", "C", "C", "C", "C", "C", "C", "C", "C", "L",
}

// Single-page layout: all AMC1 FCL.050 columns condensed onto one landscape
// page. The FSTD date column is dropped (the session date is column 1).
var easaSingleGroups = []colGroup{
	{"", 1}, {"DEPARTURE", 2}, {"ARRIVAL", 2}, {"AIRCRAFT", 2},
	{"SINGLE-PILOT", 2}, {"MULTI-PILOT", 1}, {"TOTAL TIME", 1}, {"NAME PIC", 1},
	{"LANDINGS", 2}, {"OP. CONDITION", 2}, {"PILOT FUNCTION TIME", 4},
	{"FSTD", 2}, {"REMARKS", 1},
}
var easaSingleSub = []string{
	"DATE", "PLACE", "TIME", "PLACE", "TIME", "TYPE", "REG",
	"SE", "ME", "TIME", "", "",
	"DAY", "NGT", "NIGHT", "IFR",
	"PIC", "CO-P", "DUAL", "INST",
	"TYPE", "TIME", "",
}
var easaSingleBaseW = []float64{
	14, 12, 10, 12, 10, 14, 14, 9, 9, 9, 11, 26,
	7, 7, 10, 10, 10, 10, 10, 10, 13, 10, 30,
}
var easaSingleAlign = []string{
	"C", "C", "C", "C", "C", "C", "C", "C", "C", "C", "C", "L",
	"C", "C", "C", "C", "C", "C", "C", "C", "C", "C", "L",
}

// easaRow holds the per-flight derived values shared by the layouts so
// left/right page totals can never drift apart.
type easaRow struct {
	f                            *models.Flight
	spSE, spME, mp               int
	ifr                          int
	fstdDate, fstdType, fstdTime string
	picName, remarks             string
}

func buildEASARows(page []*models.Flight, classes aircraftClassLookup, userName string, remarksMax int, strict *strictExport) []easaRow {
	rows := make([]easaRow, len(page))
	for i, f := range page {
		rd := easaRow{f: f}
		acClass := classOf(classes, f)
		rd.spSE, rd.spME, rd.mp = flightrules.RowTimes(f, acClass)
		rd.ifr = flightrules.EffectiveIFRTime(f)
		rd.fstdDate, rd.fstdType, _ = flightrules.FSTDFields(f, "02.01", fmtDec)
		if rd.fstdDate != "" {
			rd.fstdTime = fmtDec(f.SimulatedFlightTime)
		}
		rd.picName = flightrules.DisplayPICName(f, userName)
		rd.remarks = strict.remarks(f.ID, flightrules.CombinedRemarks(f), remarksMax)
		rows[i] = rd
	}
	return rows
}

// easaFSTDTotal returns the FSTD minutes a flight contributes to totals.
func easaFSTDTotal(f *models.Flight) int {
	if f.FSTDType != nil && *f.FSTDType != "" {
		return f.SimulatedFlightTime
	}
	return 0
}

// easaTotals accumulates every numeric EASA column, shared by the left and
// right pages of a spread and by the single-page layout.
type easaTotals struct {
	se, me, mp, total                       int
	ldgD, ldgN                              int
	night, ifr, pic, sic, dual, instr, fstd int
}

func (t *easaTotals) add(rd easaRow) {
	f := rd.f
	t.se += rd.spSE
	t.me += rd.spME
	t.mp += rd.mp
	t.total += f.TotalTime
	t.ldgD += f.LandingsDay
	t.ldgN += f.LandingsNight
	t.night += f.NightTime
	t.ifr += rd.ifr
	t.pic += flightrules.PICColumnTime(f)
	t.sic += flightrules.CoPilotColumnTime(f)
	t.dual += f.DualTime
	t.instr += f.DualGivenTime
	t.fstd += easaFSTDTotal(f)
}

func (t *easaTotals) addAll(o easaTotals) {
	t.se += o.se
	t.me += o.me
	t.mp += o.mp
	t.total += o.total
	t.ldgD += o.ldgD
	t.ldgN += o.ldgN
	t.night += o.night
	t.ifr += o.ifr
	t.pic += o.pic
	t.sic += o.sic
	t.dual += o.dual
	t.instr += o.instr
	t.fstd += o.fstd
}

// addBaseline opens the balance with the pilot's prior experience. se, me
// and fstd stay untouched.
func (t *easaTotals) addBaseline(b *models.FlightBaseline) {
	if !baselineApplies(b) {
		return
	}
	t.mp += b.MultiPilotMinutes
	t.total += b.TotalMinutes
	t.ldgD += b.LandingsDay
	t.ldgN += b.LandingsNight
	t.night += b.NightMinutes
	t.ifr += b.IFRMinutes
	t.pic += b.PICMinutes + b.PICUSMinutes + b.SPICMinutes
	t.sic += b.SICMinutes + b.ReliefMinutes
	t.dual += b.DualMinutes
	t.instr += b.DualGivenMinutes
}

// Cells of the left page, columns 1–12.
func easaLeftCells(rd easaRow) []string {
	f := rd.f
	return []string{
		f.Date.Format("02.01.06"),
		exportPlace(f.DepartureICAO), fmtTime(f.OffBlockTime),
		exportPlace(f.ArrivalICAO), fmtTime(f.OnBlockTime),
		f.AircraftType, f.AircraftReg,
		fmtDec(rd.spSE), fmtDec(rd.spME), fmtDec(rd.mp),
		fmtDec(f.TotalTime),
		rd.picName,
	}
}

// Cells of the right page: date, then columns 13–24.
func easaRightCells(rd easaRow) []string {
	f := rd.f
	return []string{
		f.Date.Format("02.01.06"),
		fmt.Sprintf("%d", f.LandingsDay),
		fmt.Sprintf("%d", f.LandingsNight),
		fmtDec(f.NightTime), fmtDec(rd.ifr),
		fmtDec(flightrules.PICColumnTime(f)), fmtDec(flightrules.CoPilotColumnTime(f)),
		fmtDec(f.DualTime), fmtDec(f.DualGivenTime),
		rd.fstdDate, rd.fstdType, rd.fstdTime,
		rd.remarks,
	}
}

// easaRightFSTDDate is the FSTD date column among the right page's columns
// 13–24.
const easaRightFSTDDate = 8

// withoutCol returns cells without the cell at i.
func withoutCol(cells []string, i int) []string {
	return append(cells[:i:i], cells[i+1:]...)
}

// easaSingleCells are the left page's cells, PIC name shortened, followed by
// the right page's columns 13–24 without the FSTD date.
func easaSingleCells(rd easaRow) []string {
	cells := easaLeftCells(rd)
	cells[len(cells)-1] = truncRunes(rd.picName, 16)
	return append(cells, withoutCol(easaRightCells(rd)[1:], easaRightFSTDDate)...)
}

// Value cells for the three totals rows, one builder per layout.
func easaLeftTotCells(t easaTotals) []string {
	return []string{fmtDec(t.se), fmtDec(t.me), fmtDec(t.mp), fmtDec(t.total), ""}
}

func easaRightTotCells(t easaTotals) []string {
	return []string{
		fmt.Sprintf("%d", t.ldgD), fmt.Sprintf("%d", t.ldgN),
		fmtDec(t.night), fmtDec(t.ifr),
		fmtDec(t.pic), fmtDec(t.sic),
		fmtDec(t.dual), fmtDec(t.instr),
		"", "", fmtDec(t.fstd), "",
	}
}

func easaSingleTotCells(t easaTotals) []string {
	return append(easaLeftTotCells(t), withoutCol(easaRightTotCells(t), easaRightFSTDDate)...)
}

var (
	easaLeftSheet = logbookSheet[easaRow, easaTotals]{
		easaLeftGroups, easaLeftSub, easaLeftBaseW, easaLeftAlign,
		7, "TOTAL FROM PREVIOUS PAGES", easaLeftCells, easaLeftTotCells,
	}
	easaRightSheet = logbookSheet[easaRow, easaTotals]{
		easaRightGroups, easaRightSub, easaRightBaseW, easaRightAlign,
		1, "FROM PREV PAGES", easaRightCells, easaRightTotCells,
	}
	easaSingleSheet = logbookSheet[easaRow, easaTotals]{
		easaSingleGroups, easaSingleSub, easaSingleBaseW, easaSingleAlign,
		7, "TOTAL FROM PREVIOUS PAGES", easaSingleCells, easaSingleTotCells,
	}
)

func generateEASAPDF(flights []*models.Flight, g pageGeometry, h *APIHandler, c *gin.Context, userID uuid.UUID, layout string, b *models.FlightBaseline, sigs map[uuid.UUID]*models.FlightSignature, strict *strictExport) *fpdf.Fpdf {
	aircraftList, _ := h.aircraftService.ListAircraft(c.Request.Context(), userID)
	userName := h.getUserNameFromContext(c)
	return renderEASAWith(flights, g, fleetClasses{service.NewFleetIndex(aircraftList)}, userName, layout, b, sigs, strict)
}

// renderEASA performs the actual EASA PDF rendering. Extracted so tests can
// invoke it without a full APIHandler. `sigs` carries the instructor sign-off
// of each signed flight, keyed by flight ID.
func renderEASA(flights []*models.Flight, g pageGeometry, classes aircraftClassLookup, userName, layout string, b *models.FlightBaseline, sigs map[uuid.UUID]*models.FlightSignature) *fpdf.Fpdf {
	return renderEASAWith(flights, g, classes, userName, layout, b, sigs, nil)
}

// renderEASAWith renders the EASA PDF with the audit trail of a strict-mode
// export; a nil strict renders the standard document.
func renderEASAWith(flights []*models.Flight, g pageGeometry, classes aircraftClassLookup, userName, layout string, b *models.FlightBaseline, sigs map[uuid.UUID]*models.FlightSignature, strict *strictExport) *fpdf.Fpdf {
	d := newDoc(g, easaRegulation, userName, certEASA)
	d.note = joinNotes(baselineFooterNote(b), strict.footerNote())
	d.sigs = sigs
	d.strict = strict
	var cum easaTotals
	cum.addBaseline(b)
	rows := func(remarksMax int) func([]*models.Flight) []easaRow {
		return func(page []*models.Flight) []easaRow {
			return buildEASARows(page, classes, userName, remarksMax, strict)
		}
	}
	if layout == layoutSingle {
		renderLogbookPages(d, flights, rows(26), cum, easaSingleSheet)
	} else {
		renderLogbookPages(d, flights, rows(38), cum, easaLeftSheet, easaRightSheet)
	}
	addGrandSummaryPage(d, flights, b)
	d.drawStrictAppendix(flights)
	return d.pdf
}
