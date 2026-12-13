package service

import (
	"errors"
	"strings"

	"github.com/fjaeckel/ninerlog-api/internal/airports"
)

// ErrUnknownAirport is returned for an airport code missing from the airport
// database.
var ErrUnknownAirport = errors.New("unknown airport code")

// maxHomeAirportLength is the users.home_airport column width.
const maxHomeAirportLength = 16

// NormalizeHomeAirport returns the stored form of a requested home airport:
// nil for an empty code, otherwise the airport database identifier of the
// airport whose ICAO, national or IATA code it is. Without a loaded airport
// database the code is kept as entered, upper-cased.
func NormalizeHomeAirport(code string) (*string, error) {
	code = strings.ToUpper(strings.TrimSpace(code))
	if code == "" {
		return nil, nil
	}
	if len(code) > maxHomeAirportLength {
		return nil, ErrUnknownAirport
	}
	a := airports.LookupCode(code)
	if a == nil {
		a = airports.LookupIATA(code)
	}
	if a != nil {
		ident := a.ICAO
		return &ident, nil
	}
	if airports.Count() > 0 {
		return nil, ErrUnknownAirport
	}
	return &code, nil
}
