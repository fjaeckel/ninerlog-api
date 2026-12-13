package handlers

import (
	"encoding/csv"

	"github.com/fjaeckel/ninerlog-api/internal/models"
	"github.com/go-pdf/fpdf"
	"github.com/google/uuid"
)

// renderEASA renders the standard-mode EASA PDF.
func renderEASA(flights []*models.Flight, g pageGeometry, classes aircraftClassLookup, userName, layout string, b *models.FlightBaseline, sigs map[uuid.UUID]*models.FlightSignature) *fpdf.Fpdf {
	return renderEASAWith(flights, g, classes, userName, layout, b, sigs, nil)
}

// generateFAAPDF renders the standard-mode FAA PDF.
func generateFAAPDF(flights []*models.Flight, g pageGeometry, userName, layout string, b *models.FlightBaseline, sigs map[uuid.UUID]*models.FlightSignature) *fpdf.Fpdf {
	return generateFAAPDFWith(flights, g, userName, layout, b, sigs, nil)
}

// writeStandardCSV writes the standard-mode standard CSV.
func writeStandardCSV(w *csv.Writer, flights []*models.Flight, prefs exportPrefs) {
	writeStandardCSVWith(w, flights, prefs, nil)
}

// writeEASACSV writes the standard-mode EASA CSV; prefs do not apply to it.
func writeEASACSV(w *csv.Writer, flights []*models.Flight, _ exportPrefs, userName string) {
	writeEASACSVWith(w, flights, userName, nil)
}

// writeFAACSV writes the standard-mode FAA CSV; prefs do not apply to it.
func writeFAACSV(w *csv.Writer, flights []*models.Flight, _ exportPrefs) {
	writeFAACSVWith(w, flights, nil)
}
