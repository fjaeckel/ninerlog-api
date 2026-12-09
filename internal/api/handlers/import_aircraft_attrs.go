package handlers

import (
	"strings"

	"github.com/fjaeckel/ninerlog-api/internal/api/generated"
	"github.com/fjaeckel/ninerlog-api/internal/models"
	"github.com/fjaeckel/ninerlog-api/pkg/registration"
)

// importedAircraftAttrs is the fleet data an import file carries for one registration.
type importedAircraftAttrs struct {
	class             *string
	isComplex         bool
	isHighPerformance bool
	isMultiPilot      bool
	isTailwheel       bool
}

// applyTo fills a's unset class and sets each flag attrs marks true.
func (attrs importedAircraftAttrs) applyTo(a *models.Aircraft) {
	if a.AircraftClass == nil && attrs.class != nil {
		class := *attrs.class
		a.AircraftClass = &class
	}
	a.IsComplex = a.IsComplex || attrs.isComplex
	a.IsHighPerformance = a.IsHighPerformance || attrs.isHighPerformance
	a.IsMultiPilot = a.IsMultiPilot || attrs.isMultiPilot
	a.IsTailwheel = a.IsTailwheel || attrs.isTailwheel
}

// isAircraftAttributeField reports whether f maps a column to a fleet attribute.
func isAircraftAttributeField(f generated.ImportField) bool {
	switch f {
	case generated.ImportFieldAircraftClass,
		generated.ImportFieldAircraftIsComplex,
		generated.ImportFieldAircraftIsHighPerformance,
		generated.ImportFieldAircraftIsMultiPilot,
		generated.ImportFieldAircraftIsTailwheel:
		return true
	}
	return false
}

// collectAircraftAttributesFromRows returns the aircraft attributes of the
// selected rows keyed by canonical registration: the first non-empty class no
// longer than models.MaxAircraftClassLength, upper-cased, and each flag true
// when any row marks it true. Registrations with no attribute set are omitted.
//
// isSelected receives 1-based row indices and may be nil to consider every row.
func collectAircraftAttributesFromRows(rows []map[string]string, mappings map[string]generated.ImportColumnMapping, isSelected func(rowIdx int) bool) map[string]importedAircraftAttrs {
	var regCols, attrCols []string
	for col, m := range mappings {
		switch {
		case m.TargetField == generated.ImportFieldAircraftReg:
			regCols = append(regCols, col)
		case isAircraftAttributeField(m.TargetField):
			attrCols = append(attrCols, col)
		}
	}
	if len(regCols) == 0 || len(attrCols) == 0 {
		return nil
	}

	out := make(map[string]importedAircraftAttrs)
	for i, row := range rows {
		if isSelected != nil && !isSelected(i+1) {
			continue
		}
		reg := ""
		for _, col := range regCols {
			if reg = registration.Canonical(row[col]); reg != "" {
				break
			}
		}
		if reg == "" {
			continue
		}
		attrs := out[reg]
		for _, col := range attrCols {
			val := strings.TrimSpace(row[col])
			if val == "" {
				continue
			}
			m := mappings[col]
			switch m.TargetField {
			case generated.ImportFieldAircraftClass:
				if class := strings.ToUpper(val); attrs.class == nil && len(class) <= models.MaxAircraftClassLength {
					attrs.class = &class
				}
			case generated.ImportFieldAircraftIsComplex:
				attrs.isComplex = attrs.isComplex || parseBoolish(val, m.TrueValue)
			case generated.ImportFieldAircraftIsHighPerformance:
				attrs.isHighPerformance = attrs.isHighPerformance || parseBoolish(val, m.TrueValue)
			case generated.ImportFieldAircraftIsMultiPilot:
				attrs.isMultiPilot = attrs.isMultiPilot || parseBoolish(val, m.TrueValue)
			case generated.ImportFieldAircraftIsTailwheel:
				attrs.isTailwheel = attrs.isTailwheel || parseBoolish(val, m.TrueValue)
			}
		}
		if attrs != (importedAircraftAttrs{}) {
			out[reg] = attrs
		}
	}
	return out
}
