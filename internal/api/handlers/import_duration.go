package handlers

import (
	"fmt"
	"math/big"
	"regexp"
	"strconv"
	"strings"

	"github.com/fjaeckel/ninerlog-api/internal/api/generated"
	"github.com/fjaeckel/ninerlog-api/internal/service/importtemplate"
	"github.com/fjaeckel/ninerlog-api/pkg/duration"
)

// importDurationFields are the import targets parsed as durations.
var importDurationFields = map[generated.ImportField]bool{
	generated.ImportFieldTotalTime:               true,
	generated.ImportFieldIsDual:                  true,
	generated.ImportFieldNightTime:               true,
	generated.ImportFieldCrossCountryTime:        true,
	generated.ImportFieldIfrTime:                 true,
	generated.ImportFieldActualInstrumentTime:    true,
	generated.ImportFieldSimulatedInstrumentTime: true,
	generated.ImportField("simulatedFlightTime"): true,
	generated.ImportFieldDualGivenTime:           true,
	generated.ImportField("picTime"):             true,
	generated.ImportField("dualTime"):            true,
	generated.ImportField("manualTotalTime"):     true,
}

// importDuration parses a duration cell in the mapping's duration format.
func importDuration(val string, m generated.ImportColumnMapping) (int, error) {
	if m.DurationUnit != nil && *m.DurationUnit != generated.ImportColumnMappingDurationUnitAuto {
		return parseImportDuration(val, m.DurationUnit)
	}
	if m.DurationFormat != nil {
		switch *m.DurationFormat {
		case generated.ImportColumnMappingDurationFormatDecimal:
			unit := generated.ImportColumnMappingDurationUnitDecimalHours
			return parseImportDuration(val, &unit)
		case generated.ImportColumnMappingDurationFormatMinutes:
			unit := generated.ImportColumnMappingDurationUnitMinutes
			return parseImportDuration(val, &unit)
		}
	}
	return parseImportDuration(val, nil)
}

// explicitDurationFormat reports whether m carries a non-auto duration format.
func explicitDurationFormat(m generated.ImportColumnMapping) bool {
	return (m.DurationUnit != nil && *m.DurationUnit != generated.ImportColumnMappingDurationUnitAuto) || (m.DurationFormat != nil && *m.DurationFormat != generated.ImportColumnMappingDurationFormatAuto)
}

// columnDurationUnit infers the duration unit of column col across rows.
func columnDurationUnit(rows []map[string]string, col string) duration.Unit {
	values := make([]string, len(rows))
	for i, row := range rows {
		values[i] = row[col]
	}
	return duration.InferUnit(values)
}

// resolveDurationFormats sets every auto-format duration column in mappings,
// and every auxiliary duration column the mappings leave unassigned, to
// `decimal` when its cells across rows read as decimal hours.
func resolveDurationFormats(mappings map[string]generated.ImportColumnMapping, aux map[string]importtemplate.AuxField, rows []map[string]string) {
	decimal := generated.ImportColumnMappingDurationFormatDecimal
	for col, m := range mappings {
		if !importDurationFields[m.TargetField] || explicitDurationFormat(m) {
			continue
		}
		if columnDurationUnit(rows, col) == duration.UnitDecimalHours {
			m.DurationFormat = &decimal
			mappings[col] = m
		}
	}
	for col, field := range aux {
		if field != importtemplate.AuxSICTime && field != importtemplate.AuxMultiPilotTime {
			continue
		}
		m, ok := mappings[col]
		if ok && (m.TargetField != generated.ImportFieldIgnore || explicitDurationFormat(m)) {
			continue
		}
		if columnDurationUnit(rows, col) != duration.UnitDecimalHours {
			continue
		}
		if !ok {
			m = generated.ImportColumnMapping{SourceColumn: col, TargetField: generated.ImportFieldIgnore}
		}
		m.DurationFormat = &decimal
		mappings[col] = m
	}
}

// suggestDurationFormats sets `decimal` on each suggested duration mapping
// whose column reads as decimal hours across rows.
func suggestDurationFormats(suggested []generated.ImportColumnMapping, rows []map[string]string) {
	for i, m := range suggested {
		if !importDurationFields[m.TargetField] || explicitDurationFormat(m) {
			continue
		}
		if columnDurationUnit(rows, m.SourceColumn) == duration.UnitDecimalHours {
			decimal := generated.ImportColumnMappingDurationFormatDecimal
			suggested[i].DurationFormat = &decimal
		}
	}
}

var importDecimalHours = regexp.MustCompile(`^(?:[0-9]{1,9}(?:\.[0-9]{1,6})?|\.[0-9]{1,6})$`)
var importDurationSyntax = regexp.MustCompile(`^[0-9.hHmM: \t]+$`)
var oversizedDurationNumber = regexp.MustCompile(`[0-9]{11,}`)

// boundedLegacyImportDuration parses flexible durations within database limits.
func boundedLegacyImportDuration(value string) (int, error) {
	if len(value) > 64 || !importDurationSyntax.MatchString(value) || oversizedDurationNumber.MatchString(value) {
		return 0, fmt.Errorf("invalid or excessive duration")
	}
	minutes, err := duration.ParseDuration(value)
	if err != nil {
		return 0, err
	}
	if minutes < 0 || minutes > 2147483647 {
		return 0, fmt.Errorf("duration exceeds integer-minute limit")
	}
	return minutes, nil
}

func parseImportDuration(value string, unit *generated.ImportColumnMappingDurationUnit) (int, error) {
	value = normalizeDecimalSeparator(strings.TrimSpace(value))
	if unit == nil || *unit == generated.ImportColumnMappingDurationUnitAuto {
		return boundedLegacyImportDuration(value)
	}
	// Formatted durations are independent of the bare-number unit.
	if strings.Contains(value, ":") || strings.ContainsAny(value, "hHmM") {
		return boundedLegacyImportDuration(value)
	}
	if *unit == generated.ImportColumnMappingDurationUnitMinutes {
		n, err := strconv.ParseInt(value, 10, 32)
		if err != nil || n < 0 {
			return 0, fmt.Errorf("expected non-negative integer minutes")
		}
		return int(n), nil
	}
	if *unit != generated.ImportColumnMappingDurationUnitDecimalHours {
		return 0, fmt.Errorf("invalid duration unit")
	}
	if !importDecimalHours.MatchString(value) {
		return 0, fmt.Errorf("expected decimal hours")
	}
	r, ok := new(big.Rat).SetString(value)
	if !ok {
		return 0, fmt.Errorf("invalid decimal hours")
	}
	r.Mul(r, big.NewRat(60, 1))
	r.Add(r, big.NewRat(1, 2))
	minutes := new(big.Int).Quo(r.Num(), r.Denom())
	if !minutes.IsInt64() || minutes.Int64() > 2147483647 {
		return 0, fmt.Errorf("duration exceeds integer-minute limit")
	}
	return int(minutes.Int64()), nil
}
