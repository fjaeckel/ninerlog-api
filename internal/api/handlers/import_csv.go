package handlers

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"strings"
)

// parseCSV parses an import file into its header, flight rows and, for a
// ForeFlight export, its Aircraft Table rows.
func parseCSV(data []byte) ([]string, []map[string]string, []map[string]string, error) {
	// Strip a UTF-8 byte-order mark.
	data = bytes.TrimPrefix(data, []byte("\ufeff"))

	// ForeFlight section markers.
	lines := strings.Split(string(data), "\n")
	aircraftTableIdx, flightsTableIdx := -1, -1
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "Aircraft Table") {
			aircraftTableIdx = i
		}
		if strings.HasPrefix(trimmed, "Flights Table") {
			flightsTableIdx = i
		}
	}

	var aircraftRows []map[string]string
	if aircraftTableIdx >= 0 {
		endIdx := flightsTableIdx
		if endIdx < 0 {
			endIdx = len(lines)
		}
		if aircraftTableIdx+1 < endIdx {
			_, aircraftRows, _ = parseSectionCSV([]byte(strings.Join(lines[aircraftTableIdx+1:endIdx], "\n")))
		}
	}

	csvData := data
	if flightsTableIdx >= 0 && flightsTableIdx+1 < len(lines) {
		csvData = []byte(strings.Join(lines[flightsTableIdx+1:], "\n"))
	}

	headers, rows, err := parseSectionCSV(csvData)
	if err != nil {
		return nil, nil, nil, err
	}
	return headers, rows, aircraftRows, nil
}

// countNonEmpty returns the number of non-blank cells in record.
func countNonEmpty(record []string) int {
	n := 0
	for _, cell := range record {
		if strings.TrimSpace(cell) != "" {
			n++
		}
	}
	return n
}

// parseSectionCSV parses one CSV section, detecting a semicolon, comma or tab
// delimiter, into its header and data rows.
func parseSectionCSV(csvData []byte) ([]string, []map[string]string, error) {
	// headerOnly is the widest header-only parse.
	var records, headerOnly [][]string
	for _, delim := range []rune{';', ',', '\t'} {
		reader := csv.NewReader(bytes.NewReader(csvData))
		reader.LazyQuotes = true
		reader.Comma = delim
		reader.FieldsPerRecord = -1
		recs, err := reader.ReadAll()
		if err != nil {
			continue
		}
		if len(recs) >= 2 && len(recs[0]) >= 3 {
			records = recs
			break
		}
		if len(recs) >= 1 && len(recs[0]) >= 3 && len(recs[0]) > len(headerOnly) {
			headerOnly = recs
		}
	}

	if len(records) < 2 {
		if len(headerOnly) > 0 {
			return nil, nil, fmt.Errorf("the file has a header row but no flights — export again with flights in the logbook")
		}
		return nil, nil, fmt.Errorf("could not parse as CSV (tried semicolon, comma, tab)")
	}

	// The header is the first row with at least three non-empty cells.
	headerIdx := 0
	for i, record := range records {
		if countNonEmpty(record) >= 3 {
			headerIdx = i
			break
		}
	}

	headers := records[headerIdx]
	for i := range headers {
		headers[i] = strings.TrimSpace(headers[i])
	}

	var rows []map[string]string
	for _, record := range records[headerIdx+1:] {
		if countNonEmpty(record) < 2 {
			continue
		}
		row := make(map[string]string)
		for j, h := range headers {
			if j < len(record) && h != "" {
				row[h] = strings.TrimSpace(record[j])
			}
		}
		rows = append(rows, row)
		if len(rows) > maxImportRows {
			return nil, nil, fmt.Errorf("file has too many rows (max %d)", maxImportRows)
		}
	}

	if len(rows) == 0 {
		return nil, nil, fmt.Errorf("no data rows found")
	}
	return headers, rows, nil
}
