package handlers

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"strings"
)

func parseCSV(data []byte) ([]string, []map[string]string, []map[string]string, error) {
	// Strip a UTF-8 byte-order mark before anything else looks at the bytes.
	//
	// Detection tolerates a BOM on its own, but the CSV reader does not: a
	// header written as <BOM>"Date" has its opening quote in second position,
	// so the field is not treated as quoted and the column comes through as
	// the literal `"Date"` — quotes and BOM included. It still matched, because
	// header normalisation trims both, but that raw string is what the mapping
	// screen shows the pilot and what any exact comparison sees. MyFlightbook
	// writes exactly this.
	data = bytes.TrimPrefix(data, []byte("\ufeff"))

	// ForeFlight exports have metadata preamble sections:
	// "ForeFlight Logbook Import", "Aircraft Table", "Flights Table".
	content := string(data)
	lines := strings.Split(content, "\n")

	// Find section markers
	aircraftTableIdx := -1
	flightsTableIdx := -1
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "Aircraft Table") {
			aircraftTableIdx = i
		}
		if strings.HasPrefix(trimmed, "Flights Table") {
			flightsTableIdx = i
		}
	}

	// Parse Aircraft Table if present
	var aircraftRows []map[string]string
	if aircraftTableIdx >= 0 {
		endIdx := flightsTableIdx
		if endIdx < 0 {
			endIdx = len(lines)
		}
		if aircraftTableIdx+1 < endIdx {
			acData := []byte(strings.Join(lines[aircraftTableIdx+1:endIdx], "\n"))
			_, acRows, _ := parseSectionCSV(acData)
			aircraftRows = acRows
		}
	}

	var csvData []byte
	if flightsTableIdx >= 0 && flightsTableIdx+1 < len(lines) {
		csvData = []byte(strings.Join(lines[flightsTableIdx+1:], "\n"))
	} else {
		csvData = data
	}

	headers, rows, err := parseSectionCSV(csvData)
	if err != nil {
		return nil, nil, nil, err
	}

	return headers, rows, aircraftRows, nil
}

func parseSectionCSV(csvData []byte) ([]string, []map[string]string, error) {

	// Detect delimiter by trying each.
	//
	// headerOnly remembers a delimiter that produced a plausible header row but
	// no data rows. Without it, an export of an empty logbook fell through
	// every delimiter and was reported as "could not parse as CSV", sending the
	// pilot to look for a formatting problem in a file that is formatted
	// perfectly and simply has no flights in it. SkyDemon exports exactly this
	// when the logbook is empty.
	delimiters := []rune{';', ',', '\t'}
	var records [][]string
	var headerOnly [][]string
	var err error

	for _, delim := range delimiters {
		reader := csv.NewReader(bytes.NewReader(csvData))
		reader.LazyQuotes = true
		reader.Comma = delim
		reader.FieldsPerRecord = -1 // allow variable field counts
		recs, rerr := reader.ReadAll()
		if rerr != nil {
			err = rerr
			continue
		}
		if len(recs) >= 2 && len(recs[0]) >= 3 {
			records, err = recs, nil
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
		if err != nil {
			return nil, nil, fmt.Errorf("could not parse as CSV (tried semicolon, comma, tab)")
		}
		return nil, nil, fmt.Errorf("could not parse as CSV (tried semicolon, comma, tab)")
	}

	// Find the header row (first row with multiple non-empty columns)
	headerIdx := 0
	for i, record := range records {
		nonEmpty := 0
		for _, cell := range record {
			if strings.TrimSpace(cell) != "" {
				nonEmpty++
			}
		}
		if nonEmpty >= 3 {
			headerIdx = i
			break
		}
	}

	headers := records[headerIdx]
	// Clean header names
	for i := range headers {
		headers[i] = strings.TrimSpace(headers[i])
	}

	var rows []map[string]string
	for _, record := range records[headerIdx+1:] {
		// Skip empty rows
		nonEmpty := 0
		for _, cell := range record {
			if strings.TrimSpace(cell) != "" {
				nonEmpty++
			}
		}
		if nonEmpty < 2 {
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
