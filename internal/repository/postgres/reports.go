package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/fjaeckel/ninerlog-api/internal/repository"
	"github.com/google/uuid"
	"github.com/lib/pq"
)

type reportsRepository struct {
	db *sql.DB
}

// NewReportsRepository creates the read-only repository behind the reports,
// analytics and map endpoints.
func NewReportsRepository(db *sql.DB) repository.ReportsRepository {
	return &reportsRepository{db: db}
}

// onlyFlightTime restricts an aggregate to rows that count as flight time.
// FSTD session time is recorded separately and is never summed with flight
// time (EASA AMC1 FCL.050); a passenger flight is not flight time at all.
// The Go-side counterpart is flightrules.CountsAsFlightTime.
const onlyFlightTime = " AND NOT f.is_simulator AND NOT f.is_passenger"

// reportScope carries the user and timeframe predicate shared by the
// timeframe-aware queries. All queries alias the flights table as `f`.
type reportScope struct {
	userID uuid.UUID
	months int
	// filter is ANDed onto each WHERE clause. Always restricted to rows
	// counting as flight time; additionally bounds the timeframe unless
	// covering all time.
	filter string
	args   []any
}

func newReportScope(userID uuid.UUID, months int) reportScope {
	s := reportScope{userID: userID, months: months, args: []any{userID}, filter: onlyFlightTime}
	if months > 0 {
		s.filter += " AND f.date >= date_trunc('month', CURRENT_DATE - ($2 || ' months')::interval)"
		s.args = append(s.args, months)
	}
	return s
}

// withLimit returns the scope args plus a row limit, and the placeholder that
// refers to it. A limit of zero or less yields `LIMIT ALL` and binds no
// parameter.
func (s reportScope) withLimit(limit int) ([]any, string) {
	args := make([]any, 0, len(s.args)+1)
	args = append(args, s.args...)
	if limit <= 0 {
		return args, "ALL"
	}
	args = append(args, limit)
	return args, fmt.Sprintf("$%d", len(args))
}

// queryList runs query and scans each row with scan; no rows yields an empty, non-nil slice.
func queryList[T any](ctx context.Context, db *sql.DB, query string, args []any, scan func(rowScanner) (*T, error)) ([]*T, error) {
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := []*T{}
	for rows.Next() {
		v, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// ── Map views ────────────────────────────────────────────────────────────

func (r *reportsRepository) RouteCounts(ctx context.Context, userID uuid.UUID) ([]*repository.RouteCount, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT departure_icao, arrival_icao, COUNT(*) AS flight_count
		FROM flights
		WHERE user_id = $1 AND NOT is_simulator AND NOT is_passenger
		  AND departure_icao IS NOT NULL AND departure_icao != ''
		  AND arrival_icao IS NOT NULL AND arrival_icao != ''
		GROUP BY departure_icao, arrival_icao
		ORDER BY flight_count DESC
	`, userID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var routes []*repository.RouteCount
	for rows.Next() {
		rc := &repository.RouteCount{}
		if err := rows.Scan(&rc.DepartureICAO, &rc.ArrivalICAO, &rc.FlightCount); err != nil {
			continue
		}
		routes = append(routes, rc)
	}
	return routes, rows.Err()
}

func (r *reportsRepository) AirportCounts(ctx context.Context, userID uuid.UUID) ([]*repository.AirportDirectionCount, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT icao, direction, COUNT(*) AS cnt FROM (
			SELECT departure_icao AS icao, 'dep' AS direction FROM flights
			WHERE user_id = $1 AND NOT is_simulator AND NOT is_passenger AND departure_icao IS NOT NULL AND departure_icao != ''
			UNION ALL
			SELECT arrival_icao AS icao, 'arr' AS direction FROM flights
			WHERE user_id = $1 AND NOT is_simulator AND NOT is_passenger AND arrival_icao IS NOT NULL AND arrival_icao != ''
		) sub
		GROUP BY icao, direction
		ORDER BY icao
	`, userID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var counts []*repository.AirportDirectionCount
	for rows.Next() {
		c := &repository.AirportDirectionCount{}
		if err := rows.Scan(&c.ICAO, &c.Direction, &c.Count); err != nil {
			continue
		}
		counts = append(counts, c)
	}
	return counts, rows.Err()
}

// ── Legacy trends ────────────────────────────────────────────────────────

func (r *reportsRepository) MonthlyTrends(ctx context.Context, userID uuid.UUID, months int) ([]*repository.MonthlyTrendRow, error) {
	s := newReportScope(userID, months)
	rows, err := r.db.QueryContext(ctx, `
		SELECT
			TO_CHAR(date_trunc('month', f.date), 'YYYY-MM') AS month,
			COUNT(*) AS total_flights,
			COALESCE(SUM(f.total_time), 0) AS total_minutes,
			COALESCE(SUM(f.pic_time), 0) AS pic_minutes,
			COALESCE(SUM(f.dual_time), 0) AS dual_minutes,
			COALESCE(SUM(f.night_time), 0) AS night_minutes,
			COALESCE(SUM(f.ifr_time), 0) AS ifr_minutes,
			COALESCE(SUM(f.landings_day), 0) AS landings_day,
			COALESCE(SUM(f.landings_night), 0) AS landings_night
		FROM flights f
		WHERE f.user_id = $1`+s.filter+`
		GROUP BY date_trunc('month', f.date)
		ORDER BY date_trunc('month', f.date) ASC
	`, s.args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var monthly []*repository.MonthlyTrendRow
	for rows.Next() {
		t := &repository.MonthlyTrendRow{}
		if err := rows.Scan(
			&t.Month, &t.TotalFlights, &t.TotalMinutes,
			&t.PICMinutes, &t.DualMinutes, &t.NightMinutes, &t.IFRMinutes,
			&t.LandingsDay, &t.LandingsNight,
		); err != nil {
			return nil, err
		}
		monthly = append(monthly, t)
	}
	return monthly, rows.Err()
}

func (r *reportsRepository) AircraftTypeTrends(ctx context.Context, userID uuid.UUID, months int) ([]*repository.AircraftTypeTrendRow, error) {
	s := newReportScope(userID, months)
	rows, err := r.db.QueryContext(ctx, `
		SELECT
			f.aircraft_type,
			COUNT(*) AS total_flights,
			COALESCE(SUM(f.total_time), 0) AS total_minutes
		FROM flights f
		WHERE f.user_id = $1`+s.filter+`
		GROUP BY f.aircraft_type
		ORDER BY total_minutes DESC
	`, s.args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var byAircraft []*repository.AircraftTypeTrendRow
	for rows.Next() {
		ab := &repository.AircraftTypeTrendRow{}
		if err := rows.Scan(&ab.AircraftType, &ab.TotalFlights, &ab.TotalMinutes); err != nil {
			return nil, err
		}
		byAircraft = append(byAircraft, ab)
	}
	return byAircraft, rows.Err()
}

func (r *reportsRepository) StatsByClass(ctx context.Context, userID uuid.UUID, months int) ([]*repository.ClassStatRow, error) {
	s := newReportScope(userID, months)
	rows, err := r.db.QueryContext(ctx, `
		SELECT COALESCE(a.aircraft_class, 'Unclassified') as class,
			COUNT(*) as flights,
			COALESCE(SUM(f.total_time), 0) as minutes,
			COALESCE(SUM(f.pic_time), 0) as pic_minutes,
			COALESCE(SUM(f.dual_time), 0) as dual_minutes,
			COALESCE(SUM(f.landings_day + f.landings_night), 0) as landings
		FROM flights f
		LEFT JOIN aircraft a ON a.registration = f.aircraft_reg AND a.user_id = f.user_id
			AND f.date BETWEEN COALESCE(a.valid_from, '-infinity'::date) AND COALESCE(a.valid_to, 'infinity'::date)
		WHERE f.user_id = $1`+s.filter+`
		GROUP BY COALESCE(a.aircraft_class, 'Unclassified')
		ORDER BY minutes DESC
	`, s.args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var byClass []*repository.ClassStatRow
	for rows.Next() {
		cs := &repository.ClassStatRow{}
		if err := rows.Scan(&cs.Class, &cs.Flights, &cs.Minutes, &cs.PICMinutes, &cs.DualMinutes, &cs.Landings); err != nil {
			continue
		}
		byClass = append(byClass, cs)
	}
	return byClass, rows.Err()
}

func (r *reportsRepository) StatsByCategory(ctx context.Context, userID uuid.UUID, months int) ([]*repository.CategoryStatRow, error) {
	s := newReportScope(userID, months)
	rows, err := r.db.QueryContext(ctx, `
		SELECT category, COUNT(*) as flights,
			COALESCE(SUM(pic_time), 0) as pic_minutes,
			COALESCE(SUM(dual_time), 0) as dual_minutes
		FROM (
			SELECT f.pic_time, f.dual_time, 'Tailwheel' as category
			FROM flights f JOIN aircraft a ON a.registration = f.aircraft_reg AND a.user_id = f.user_id
			AND f.date BETWEEN COALESCE(a.valid_from, '-infinity'::date) AND COALESCE(a.valid_to, 'infinity'::date)
			WHERE f.user_id = $1 AND a.is_tailwheel`+s.filter+`
			UNION ALL
			SELECT f.pic_time, f.dual_time, 'Complex' as category
			FROM flights f JOIN aircraft a ON a.registration = f.aircraft_reg AND a.user_id = f.user_id
			AND f.date BETWEEN COALESCE(a.valid_from, '-infinity'::date) AND COALESCE(a.valid_to, 'infinity'::date)
			WHERE f.user_id = $1 AND a.is_complex`+s.filter+`
			UNION ALL
			SELECT f.pic_time, f.dual_time, 'High Performance' as category
			FROM flights f JOIN aircraft a ON a.registration = f.aircraft_reg AND a.user_id = f.user_id
			AND f.date BETWEEN COALESCE(a.valid_from, '-infinity'::date) AND COALESCE(a.valid_to, 'infinity'::date)
			WHERE f.user_id = $1 AND a.is_high_performance`+s.filter+`
		) sub
		GROUP BY category
		ORDER BY COALESCE(SUM(pic_time), 0) + COALESCE(SUM(dual_time), 0) DESC
	`, s.args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var byCategory []*repository.CategoryStatRow
	for rows.Next() {
		cs := &repository.CategoryStatRow{}
		if err := rows.Scan(&cs.Category, &cs.Flights, &cs.PICMinutes, &cs.DualMinutes); err != nil {
			continue
		}
		byCategory = append(byCategory, cs)
	}
	return byCategory, rows.Err()
}

// ── Analytics: totals & time series ──────────────────────────────────────

func (r *reportsRepository) Totals(ctx context.Context, userID uuid.UUID, months int) (*repository.AnalyticsTotals, error) {
	s := newReportScope(userID, months)
	t := &repository.AnalyticsTotals{}
	var first, last sql.NullTime

	err := r.db.QueryRowContext(ctx, `
		SELECT
			COUNT(*),
			COALESCE(SUM(f.total_time), 0),
			COALESCE(SUM(f.pic_time), 0),
			COALESCE(SUM(f.sic_time), 0),
			COALESCE(SUM(f.dual_time), 0),
			COALESCE(SUM(f.dual_given_time), 0),
			COALESCE(SUM(f.picus_time), 0),
			COALESCE(SUM(f.spic_time), 0),
			COALESCE(SUM(f.examiner_time), 0),
			COALESCE(SUM(f.relief_time), 0),
			COALESCE(SUM(f.solo_time), 0),
			COALESCE(SUM(f.night_time), 0),
			COALESCE(SUM(f.ifr_time), 0),
			COALESCE(SUM(f.actual_instrument_time), 0),
			COALESCE(SUM(f.simulated_instrument_time), 0),
			COALESCE(SUM(f.cross_country_time), 0),
			COALESCE(SUM(LEAST(f.pic_time, f.cross_country_time)), 0),
			COALESCE(SUM(f.multi_pilot_time), 0),
			COALESCE(SUM(f.simulated_flight_time), 0),
			COALESCE(SUM(f.ground_training_time), 0),
			COALESCE(SUM(f.landings_day), 0),
			COALESCE(SUM(f.landings_night), 0),
			COALESCE(SUM(f.takeoffs_day), 0),
			COALESCE(SUM(f.takeoffs_night), 0),
			COALESCE(SUM(f.approaches_count), 0),
			COALESCE(SUM(f.holds), 0),
			COALESCE(SUM(f.distance), 0)::float8,
			COUNT(DISTINCT f.aircraft_reg),
			COUNT(DISTINCT f.aircraft_type),
			MIN(f.date), MAX(f.date)
		FROM flights f
		WHERE f.user_id = $1`+s.filter,
		s.args...,
	).Scan(
		&t.TotalFlights, &t.TotalMinutes, &t.PicMinutes, &t.SicMinutes, &t.DualMinutes,
		&t.DualGivenMinutes, &t.PicusMinutes, &t.SpicMinutes, &t.ExaminerMinutes,
		&t.ReliefMinutes, &t.SoloMinutes, &t.NightMinutes, &t.IfrMinutes,
		&t.ActualInstrumentMinutes, &t.SimulatedInstrumentMinutes, &t.CrossCountryMinutes,
		&t.CrossCountryPicMinutes,
		&t.MultiPilotMinutes, &t.SimulatedFlightMinutes, &t.GroundTrainingMinutes,
		&t.LandingsDay, &t.LandingsNight, &t.TakeoffsDay, &t.TakeoffsNight,
		&t.Approaches, &t.Holds, &t.DistanceNM,
		&t.DistinctRegistrations, &t.DistinctTypes,
		&first, &last,
	)
	if err != nil {
		return nil, err
	}
	if first.Valid {
		f := first.Time
		t.FirstFlightDate = &f
	}
	if last.Valid {
		l := last.Time
		t.LastFlightDate = &l
	}
	return t, nil
}

func (r *reportsRepository) Monthly(ctx context.Context, userID uuid.UUID, months int) ([]*repository.AnalyticsMonthRow, error) {
	s := newReportScope(userID, months)
	return queryList(ctx, r.db, `
		SELECT
			TO_CHAR(date_trunc('month', f.date), 'YYYY-MM'),
			COUNT(*),
			COALESCE(SUM(f.total_time), 0),
			COALESCE(SUM(f.pic_time), 0),
			COALESCE(SUM(f.sic_time), 0),
			COALESCE(SUM(f.dual_time), 0),
			COALESCE(SUM(f.dual_given_time), 0),
			COALESCE(SUM(f.solo_time), 0),
			COALESCE(SUM(f.night_time), 0),
			COALESCE(SUM(f.ifr_time), 0),
			COALESCE(SUM(f.landings_day), 0),
			COALESCE(SUM(f.landings_night), 0),
			COALESCE(SUM(f.distance), 0)::float8
		FROM flights f
		WHERE f.user_id = $1`+s.filter+`
		GROUP BY date_trunc('month', f.date)
		ORDER BY date_trunc('month', f.date) ASC`,
		s.args, func(row rowScanner) (*repository.AnalyticsMonthRow, error) {
			p := &repository.AnalyticsMonthRow{}
			return p, row.Scan(
				&p.Month, &p.Flights, &p.TotalMinutes, &p.PicMinutes, &p.SicMinutes,
				&p.DualMinutes, &p.DualGivenMinutes, &p.SoloMinutes, &p.NightMinutes,
				&p.IfrMinutes, &p.LandingsDay, &p.LandingsNight, &p.DistanceNM,
			)
		})
}

func (r *reportsRepository) Yearly(ctx context.Context, userID uuid.UUID, months int) ([]*repository.AnalyticsYearRow, error) {
	s := newReportScope(userID, months)
	return queryList(ctx, r.db, `
		SELECT
			EXTRACT(YEAR FROM f.date)::int,
			COUNT(*),
			COALESCE(SUM(f.total_time), 0),
			COALESCE(SUM(f.pic_time), 0),
			COALESCE(SUM(f.dual_time), 0),
			COALESCE(SUM(f.night_time), 0),
			COALESCE(SUM(f.ifr_time), 0),
			COALESCE(SUM(f.landings_day + f.landings_night), 0),
			COALESCE(SUM(f.distance), 0)::float8
		FROM flights f
		WHERE f.user_id = $1`+s.filter+`
		GROUP BY 1
		ORDER BY 1 ASC`,
		s.args, func(row rowScanner) (*repository.AnalyticsYearRow, error) {
			p := &repository.AnalyticsYearRow{}
			return p, row.Scan(
				&p.Year, &p.Flights, &p.TotalMinutes, &p.PicMinutes, &p.DualMinutes,
				&p.NightMinutes, &p.IfrMinutes, &p.Landings, &p.DistanceNM,
			)
		})
}

func (r *reportsRepository) CarriedForwardMinutes(ctx context.Context, userID uuid.UUID, months int) (int, error) {
	if months <= 0 {
		return 0, nil
	}
	var earlier int
	if err := r.db.QueryRowContext(ctx, `
		SELECT COALESCE(SUM(f.total_time), 0)
		FROM flights f
		WHERE f.user_id = $1 AND NOT f.is_simulator AND NOT f.is_passenger
		  AND f.date < date_trunc('month', CURRENT_DATE - ($2 || ' months')::interval)`,
		userID, months,
	).Scan(&earlier); err != nil {
		return 0, err
	}
	return earlier, nil
}

// ── Analytics: aircraft ──────────────────────────────────────────────────

func (r *reportsRepository) ByAircraft(ctx context.Context, userID uuid.UUID, months, limit int, byRegistration bool) ([]*repository.AnalyticsAircraftRow, error) {
	s := newReportScope(userID, months)
	groupCol := "f.aircraft_type"
	subLabel := `NULLIF(TRIM(CONCAT_WS(' ', MIN(a.make), MIN(a.model))), '')`
	if byRegistration {
		groupCol = "f.aircraft_reg"
		// MIN() picks a stable representative when a registration has been
		// flown under more than one type designation.
		subLabel = `COALESCE(NULLIF(TRIM(CONCAT_WS(' ', MIN(a.make), MIN(a.model))), ''), MIN(f.aircraft_type))`
	}
	join := " LEFT JOIN aircraft a ON a.registration = f.aircraft_reg AND a.user_id = f.user_id AND f.date BETWEEN COALESCE(a.valid_from, '-infinity'::date) AND COALESCE(a.valid_to, 'infinity'::date)"

	args, limitPh := s.withLimit(limit)
	return queryList(ctx, r.db, `
		SELECT
			`+groupCol+`,
			`+subLabel+`,
			COUNT(*),
			COALESCE(SUM(f.total_time), 0),
			COALESCE(SUM(f.pic_time), 0),
			COALESCE(SUM(f.dual_time), 0),
			COALESCE(SUM(f.night_time), 0),
			COALESCE(SUM(f.ifr_time), 0),
			COALESCE(SUM(f.landings_day + f.landings_night), 0),
			COALESCE(SUM(f.distance), 0)::float8,
			MIN(f.date), MAX(f.date)
		FROM flights f`+join+`
		WHERE f.user_id = $1`+s.filter+`
		GROUP BY `+groupCol+`
		ORDER BY COALESCE(SUM(f.total_time), 0) DESC, COUNT(*) DESC
		LIMIT `+limitPh,
		args, scanAnalyticsAircraftRow)
}

func scanAnalyticsAircraftRow(row rowScanner) (*repository.AnalyticsAircraftRow, error) {
	r := &repository.AnalyticsAircraftRow{}
	var sub sql.NullString
	var first, last sql.NullTime
	if err := row.Scan(
		&r.Label, &sub, &r.Flights, &r.TotalMinutes, &r.PicMinutes, &r.DualMinutes,
		&r.NightMinutes, &r.IfrMinutes, &r.Landings, &r.DistanceNM, &first, &last,
	); err != nil {
		return nil, err
	}
	if sub.Valid {
		v := sub.String
		r.SubLabel = &v
	}
	if first.Valid {
		f := first.Time
		r.FirstFlightDate = &f
	}
	if last.Valid {
		l := last.Time
		r.LastFlightDate = &l
	}
	return r, nil
}

func (r *reportsRepository) ByClass(ctx context.Context, userID uuid.UUID, months int) ([]*repository.AnalyticsGroupRow, error) {
	s := newReportScope(userID, months)
	return queryList(ctx, r.db, `
		SELECT
			COALESCE(a.aircraft_class, 'Unclassified'),
			COUNT(*),
			COALESCE(SUM(f.total_time), 0),
			COALESCE(SUM(f.pic_time), 0),
			COALESCE(SUM(f.dual_time), 0),
			COALESCE(SUM(f.landings_day + f.landings_night), 0)
		FROM flights f
		LEFT JOIN aircraft a ON a.registration = f.aircraft_reg AND a.user_id = f.user_id
			AND f.date BETWEEN COALESCE(a.valid_from, '-infinity'::date) AND COALESCE(a.valid_to, 'infinity'::date)
		WHERE f.user_id = $1`+s.filter+`
		GROUP BY COALESCE(a.aircraft_class, 'Unclassified')
		ORDER BY 3 DESC`,
		s.args, scanAnalyticsGroupRow)
}

func (r *reportsRepository) ByCategory(ctx context.Context, userID uuid.UUID, months int) ([]*repository.AnalyticsGroupRow, error) {
	s := newReportScope(userID, months)
	// A flight can be tailwheel *and* complex, so the categories are unioned
	// rather than grouped — rows deliberately overlap.
	return queryList(ctx, r.db, `
		SELECT label, COUNT(*),
			COALESCE(SUM(total_time), 0),
			COALESCE(SUM(pic_time), 0),
			COALESCE(SUM(dual_time), 0),
			COALESCE(SUM(landings), 0)
		FROM (
			SELECT 'Tailwheel' AS label, f.total_time, f.pic_time, f.dual_time,
			       f.landings_day + f.landings_night AS landings
			FROM flights f
			JOIN aircraft a ON a.registration = f.aircraft_reg AND a.user_id = f.user_id
			AND f.date BETWEEN COALESCE(a.valid_from, '-infinity'::date) AND COALESCE(a.valid_to, 'infinity'::date)
			WHERE f.user_id = $1 AND a.is_tailwheel`+s.filter+`
			UNION ALL
			SELECT 'Complex', f.total_time, f.pic_time, f.dual_time,
			       f.landings_day + f.landings_night
			FROM flights f
			JOIN aircraft a ON a.registration = f.aircraft_reg AND a.user_id = f.user_id
			AND f.date BETWEEN COALESCE(a.valid_from, '-infinity'::date) AND COALESCE(a.valid_to, 'infinity'::date)
			WHERE f.user_id = $1 AND a.is_complex`+s.filter+`
			UNION ALL
			SELECT 'High Performance', f.total_time, f.pic_time, f.dual_time,
			       f.landings_day + f.landings_night
			FROM flights f
			JOIN aircraft a ON a.registration = f.aircraft_reg AND a.user_id = f.user_id
			AND f.date BETWEEN COALESCE(a.valid_from, '-infinity'::date) AND COALESCE(a.valid_to, 'infinity'::date)
			WHERE f.user_id = $1 AND a.is_high_performance`+s.filter+`
		) sub
		GROUP BY label
		ORDER BY 3 DESC`,
		s.args, scanAnalyticsGroupRow)
}

func scanAnalyticsGroupRow(row rowScanner) (*repository.AnalyticsGroupRow, error) {
	r := &repository.AnalyticsGroupRow{}
	return r, row.Scan(&r.Label, &r.Flights, &r.TotalMinutes, &r.PicMinutes, &r.DualMinutes, &r.Landings)
}

// ── Analytics: places ────────────────────────────────────────────────────

func (r *reportsRepository) ByAirport(ctx context.Context, userID uuid.UUID, months, limit int) ([]*repository.AnalyticsAirportRow, error) {
	s := newReportScope(userID, months)
	// `flights` counts each flight once even when it departs and arrives at
	// the same airport, which is why the departure/arrival legs are counted
	// separately from the DISTINCT flight id.
	args, limitPh := s.withLimit(limit)
	return queryList(ctx, r.db, `
		SELECT icao,
			COALESCE(SUM(CASE WHEN role = 'dep' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN role = 'arr' THEN 1 ELSE 0 END), 0),
			COUNT(DISTINCT flight_id)
		FROM (
			SELECT UPPER(f.departure_icao) AS icao, 'dep' AS role, f.id AS flight_id
			FROM flights f
			WHERE f.user_id = $1 AND f.departure_icao IS NOT NULL AND f.departure_icao <> ''`+s.filter+`
			UNION ALL
			SELECT UPPER(f.arrival_icao), 'arr', f.id
			FROM flights f
			WHERE f.user_id = $1 AND f.arrival_icao IS NOT NULL AND f.arrival_icao <> ''`+s.filter+`
		) legs
		GROUP BY icao
		ORDER BY COUNT(DISTINCT flight_id) DESC, icao ASC
		LIMIT `+limitPh,
		args, func(row rowScanner) (*repository.AnalyticsAirportRow, error) {
			r := &repository.AnalyticsAirportRow{}
			return r, row.Scan(&r.ICAO, &r.Departures, &r.Arrivals, &r.Flights)
		})
}

func (r *reportsRepository) ByRoute(ctx context.Context, userID uuid.UUID, months, limit int) ([]*repository.AnalyticsRouteRow, error) {
	s := newReportScope(userID, months)
	args, limitPh := s.withLimit(limit)
	return queryList(ctx, r.db, `
		SELECT UPPER(f.departure_icao), UPPER(f.arrival_icao),
			COUNT(*),
			COALESCE(SUM(f.total_time), 0),
			COALESCE(MAX(f.distance), 0)::float8
		FROM flights f
		WHERE f.user_id = $1 AND NOT f.is_simulator AND NOT f.is_passenger
		  AND f.departure_icao IS NOT NULL AND f.departure_icao <> ''
		  AND f.arrival_icao IS NOT NULL AND f.arrival_icao <> ''`+s.filter+`
		GROUP BY 1, 2
		ORDER BY COUNT(*) DESC, COALESCE(SUM(f.total_time), 0) DESC
		LIMIT `+limitPh,
		args, func(row rowScanner) (*repository.AnalyticsRouteRow, error) {
			r := &repository.AnalyticsRouteRow{}
			return r, row.Scan(&r.DepartureICAO, &r.ArrivalICAO, &r.Flights, &r.TotalMinutes, &r.DistanceNM)
		})
}

// ── Analytics: people ────────────────────────────────────────────────────

// sqlPersonNameWS matches every rune unicode.IsSpace reports as whitespace.
const sqlPersonNameWS = `'[[:space:]\u0085   -     　]+'`

// sqlNormalizedName is the SQL form of flightrules.NormalizeName applied to expr.
func sqlNormalizedName(expr string) string {
	return "LOWER(BTRIM(REGEXP_REPLACE(COALESCE(" + expr + ", ''), " + sqlPersonNameWS + ", ' ', 'g')))"
}

// sqlReversedCommaName is the SQL form of flightrules' "last, first" →
// "first last" reversal applied to a normalized name; NULL when it does not apply.
func sqlReversedCommaName(norm string) string {
	return "(CASE WHEN LENGTH(" + norm + ") - LENGTH(REPLACE(" + norm + ", ',', '')) = 1" +
		" AND BTRIM(SPLIT_PART(" + norm + ", ',', 1)) <> ''" +
		" AND BTRIM(SPLIT_PART(" + norm + ", ',', 2)) <> ''" +
		" THEN BTRIM(SPLIT_PART(" + norm + ", ',', 2)) || ' ' || BTRIM(SPLIT_PART(" + norm + ", ',', 1)) END)"
}

// sqlOwnerCTE selects the logbook owner's normalized name as owner.n.
var sqlOwnerCTE = `owner AS (
			SELECT ` + sqlNormalizedName("u.name") + ` AS n FROM users u WHERE u.id = $1
		)`

// sqlNotOwner is the SQL form of !flightrules.MatchesUser(nameExpr, owner name).
func sqlNotOwner(nameExpr string) string {
	c := sqlNormalizedName(nameExpr)
	return `NOT EXISTS (
				SELECT 1 FROM owner o
				WHERE o.n <> '' AND ` + c + ` <> ''
				  AND (` + c + ` = o.n
				    OR ` + sqlReversedCommaName(c) + ` = o.n
				    OR ` + sqlReversedCommaName("o.n") + ` = ` + c + `)
			)`
}

func (r *reportsRepository) ByInstructor(ctx context.Context, userID uuid.UUID, months, limit int) ([]*repository.AnalyticsPersonRow, error) {
	s := newReportScope(userID, months)
	args, limitPh := s.withLimit(limit)
	// Sources: flights.instructor_name and Instructor/Examiner crew entries
	// other than the owner. People fold as in ByCrew, with instructor_name
	// following the contact link of a same-named crew entry on its flight;
	// each flight counts once per person.
	return queryList(ctx, r.db, `
		WITH `+sqlOwnerCTE+`,
		named AS (
			SELECT
				COALESCE(linked.contact_id::text, c.id::text, 'name:' || LOWER(TRIM(f.instructor_name))) AS person_key,
				f.id AS flight_id, TRIM(COALESCE(lc.name, c.name, f.instructor_name)) AS name,
				f.date, f.dual_time, 0 AS source
			FROM flights f
			LEFT JOIN LATERAL (
				SELECT cm.contact_id
				FROM flight_crew_members cm
				WHERE cm.flight_id = f.id AND cm.contact_id IS NOT NULL
				  AND cm.role IN ('Instructor', 'Examiner')
				  AND LOWER(TRIM(cm.name)) = LOWER(TRIM(f.instructor_name))
				ORDER BY cm.role, cm.id
				LIMIT 1
			) linked ON true
			LEFT JOIN contacts lc ON lc.id = linked.contact_id
			LEFT JOIN contacts c
				ON c.user_id = f.user_id
				AND LOWER(TRIM(c.name)) = LOWER(TRIM(f.instructor_name))
			WHERE f.user_id = $1 AND TRIM(COALESCE(f.instructor_name, '')) <> ''`+s.filter+`
			UNION ALL
			SELECT
				COALESCE(cm.contact_id::text, c.id::text, 'name:' || LOWER(TRIM(cm.name))),
				f.id, TRIM(COALESCE(lc.name, c.name, cm.name)),
				f.date, f.dual_time, 1
			FROM flight_crew_members cm
			JOIN flights f ON f.id = cm.flight_id
			LEFT JOIN contacts lc ON lc.id = cm.contact_id
			LEFT JOIN contacts c
				ON c.user_id = f.user_id
				AND LOWER(TRIM(c.name)) = LOWER(TRIM(cm.name))
			WHERE f.user_id = $1 AND TRIM(COALESCE(cm.name, '')) <> ''
			  AND cm.role IN ('Instructor', 'Examiner')
			  AND `+sqlNotOwner("cm.name")+s.filter+`
		),
		per_flight AS (
			SELECT DISTINCT ON (person_key, flight_id)
				person_key, flight_id, name, date, dual_time
			FROM named
			ORDER BY person_key, flight_id, source
		)
		SELECT
			(ARRAY_AGG(name ORDER BY date DESC))[1],
			COUNT(*),
			COALESCE(SUM(dual_time), 0),
			MAX(date)
		FROM per_flight
		GROUP BY person_key
		ORDER BY 3 DESC, 2 DESC
		LIMIT `+limitPh,
		args, scanAnalyticsPersonRow)
}

func (r *reportsRepository) ByCrew(ctx context.Context, userID uuid.UUID, months, limit int) ([]*repository.AnalyticsPersonRow, error) {
	s := newReportScope(userID, months)
	args, limitPh := s.withLimit(limit)
	// One row per person, never per (name, role): entries linked to the same
	// contact are one person, and entries that never got linked still fold in
	// by trimmed case-insensitive name — first onto the contact holding that
	// name (contact names are unique per user, case-insensitively), then onto
	// each other. The inner rollup is per person-and-role so the outer one
	// can order each person's roles by time together and surface the
	// most-flown one as Role. A person with a contact is shown under the
	// contact's name, anyone else under the most recent spelling. Entries
	// naming the owner are excluded.
	return queryList(ctx, r.db, `
		WITH `+sqlOwnerCTE+`,
		per_role AS (
			SELECT
				COALESCE(cm.contact_id::text, c.id::text, 'name:' || LOWER(TRIM(cm.name))) AS person_key,
				MAX(COALESCE(cm.contact_id::text, c.id::text)) AS contact_id,
				cm.role::text AS role,
				(ARRAY_AGG(TRIM(COALESCE(lc.name, c.name, cm.name)) ORDER BY f.date DESC))[1] AS name,
				COUNT(*) AS flights,
				COALESCE(SUM(f.total_time), 0) AS minutes,
				MAX(f.date) AS last_date
			FROM flight_crew_members cm
			JOIN flights f ON f.id = cm.flight_id
			LEFT JOIN contacts lc ON lc.id = cm.contact_id
			LEFT JOIN contacts c
				ON c.user_id = f.user_id
				AND LOWER(TRIM(c.name)) = LOWER(TRIM(cm.name))
			WHERE f.user_id = $1 AND TRIM(COALESCE(cm.name, '')) <> ''
			  AND `+sqlNotOwner("cm.name")+s.filter+`
			GROUP BY 1, cm.role
		)
		SELECT
			(ARRAY_AGG(name ORDER BY last_date DESC))[1],
			MAX(contact_id),
			(ARRAY_AGG(role ORDER BY minutes DESC))[1],
			ARRAY_AGG(role ORDER BY minutes DESC),
			COALESCE(SUM(flights), 0)::int,
			COALESCE(SUM(minutes), 0)::int,
			MAX(last_date)
		FROM per_role
		GROUP BY person_key
		ORDER BY 6 DESC, 5 DESC
		LIMIT `+limitPh,
		args, scanAnalyticsCrewRow)
}

func scanAnalyticsPersonRow(row rowScanner) (*repository.AnalyticsPersonRow, error) {
	p := &repository.AnalyticsPersonRow{}
	var last sql.NullTime
	if err := row.Scan(&p.Name, &p.Flights, &p.TotalMinutes, &last); err != nil {
		return nil, err
	}
	if last.Valid {
		l := last.Time
		p.LastFlightDate = &l
	}
	return p, nil
}

func scanAnalyticsCrewRow(row rowScanner) (*repository.AnalyticsPersonRow, error) {
	p := &repository.AnalyticsPersonRow{}
	var contactID, role sql.NullString
	var roles pq.StringArray
	var last sql.NullTime
	if err := row.Scan(&p.Name, &contactID, &role, &roles, &p.Flights, &p.TotalMinutes, &last); err != nil {
		return nil, err
	}
	if contactID.Valid && contactID.String != "" {
		v := contactID.String
		p.ContactID = &v
	}
	if role.Valid && role.String != "" {
		v := role.String
		p.Role = &v
	}
	p.Roles = []string(roles)
	if last.Valid {
		l := last.Time
		p.LastFlightDate = &l
	}
	return p, nil
}

// ── Analytics: instrument ────────────────────────────────────────────────

func (r *reportsRepository) ApproachTypes(ctx context.Context, userID uuid.UUID, months int) ([]*repository.AnalyticsApproachTypeRow, error) {
	s := newReportScope(userID, months)
	// A flight with no structured approaches stores the JSON scalar `null`
	// rather than an empty array, and jsonb_array_elements rejects scalars —
	// so anything that is not an array is normalised away before unnesting.
	return queryList(ctx, r.db, `
		SELECT COALESCE(NULLIF(elem->>'type', ''), 'Unknown'), COUNT(*)
		FROM flights f
		CROSS JOIN LATERAL jsonb_array_elements(
			CASE WHEN jsonb_typeof(f.approaches) = 'array'
			     THEN f.approaches ELSE '[]'::jsonb END
		) AS elem
		WHERE f.user_id = $1`+s.filter+`
		GROUP BY 1
		ORDER BY 2 DESC, 1 ASC`,
		s.args, func(row rowScanner) (*repository.AnalyticsApproachTypeRow, error) {
			r := &repository.AnalyticsApproachTypeRow{}
			return r, row.Scan(&r.Type, &r.Count)
		})
}

func (r *reportsRepository) ApproachesCountTotal(ctx context.Context, userID uuid.UUID, months int) (int, error) {
	s := newReportScope(userID, months)
	var counted int
	if err := r.db.QueryRowContext(ctx,
		`SELECT COALESCE(SUM(f.approaches_count), 0) FROM flights f WHERE f.user_id = $1`+s.filter,
		s.args...,
	).Scan(&counted); err != nil {
		return 0, err
	}
	return counted, nil
}

// ── Analytics: pattern histograms ────────────────────────────────────────

func (r *reportsRepository) DayOfWeekBuckets(ctx context.Context, userID uuid.UUID, months int) (map[int]repository.AnalyticsBucket, error) {
	return r.buckets(ctx, userID, months, "EXTRACT(ISODOW FROM f.date)::int", "")
}

func (r *reportsRepository) MonthOfYearBuckets(ctx context.Context, userID uuid.UUID, months int) (map[int]repository.AnalyticsBucket, error) {
	return r.buckets(ctx, userID, months, "EXTRACT(MONTH FROM f.date)::int", "")
}

func (r *reportsRepository) HourOfDayBuckets(ctx context.Context, userID uuid.UUID, months int) (map[int]repository.AnalyticsBucket, error) {
	return r.buckets(ctx, userID, months,
		"EXTRACT(HOUR FROM COALESCE(f.off_block_time, f.departure_time))::int",
		" AND COALESCE(f.off_block_time, f.departure_time) IS NOT NULL")
}

func (r *reportsRepository) DurationBuckets(ctx context.Context, userID uuid.UUID, months int) (map[int]repository.AnalyticsBucket, error) {
	return r.buckets(ctx, userID, months, `CASE
			WHEN f.total_time < 30 THEN 0
			WHEN f.total_time < 60 THEN 1
			WHEN f.total_time < 120 THEN 2
			WHEN f.total_time < 180 THEN 3
			WHEN f.total_time < 300 THEN 4
			ELSE 5 END`, "")
}

// buckets groups flights by an arbitrary integer key expression. keyExpr and
// extra are fixed strings supplied by the methods above, never caller input.
func (r *reportsRepository) buckets(ctx context.Context, userID uuid.UUID, months int, keyExpr, extra string) (map[int]repository.AnalyticsBucket, error) {
	s := newReportScope(userID, months)
	rows, err := r.db.QueryContext(ctx, `
		SELECT `+keyExpr+` AS k, COUNT(*), COALESCE(SUM(f.total_time), 0)
		FROM flights f
		WHERE f.user_id = $1`+s.filter+extra+`
		GROUP BY k`,
		s.args...,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := map[int]repository.AnalyticsBucket{}
	for rows.Next() {
		var k int
		var b repository.AnalyticsBucket
		if err := rows.Scan(&k, &b.Flights, &b.TotalMinutes); err != nil {
			return nil, err
		}
		out[k] = b
	}
	return out, rows.Err()
}

// ── Analytics: records ───────────────────────────────────────────────────

func (r *reportsRepository) LongestFlight(ctx context.Context, userID uuid.UUID, months int) (*repository.AnalyticsFlightRef, error) {
	return r.recordFlight(ctx, userID, months, "f.total_time")
}

func (r *reportsRepository) FarthestFlight(ctx context.Context, userID uuid.UUID, months int) (*repository.AnalyticsFlightRef, error) {
	return r.recordFlight(ctx, userID, months, "f.distance")
}

// recordFlight returns the top flight by the given column (a fixed string
// supplied by the two methods above, never caller input), or nil when the
// timeframe holds no flights.
func (r *reportsRepository) recordFlight(ctx context.Context, userID uuid.UUID, months int, orderBy string) (*repository.AnalyticsFlightRef, error) {
	s := newReportScope(userID, months)
	var (
		ref      repository.AnalyticsFlightRef
		reg, typ sql.NullString
		dep, arr sql.NullString
	)
	err := r.db.QueryRowContext(ctx, `
		SELECT f.id, f.date, f.aircraft_reg, f.aircraft_type,
		       f.departure_icao, f.arrival_icao, f.total_time, f.distance::float8
		FROM flights f
		WHERE f.user_id = $1`+s.filter+`
		ORDER BY `+orderBy+` DESC, f.date DESC
		LIMIT 1`,
		s.args...,
	).Scan(&ref.ID, &ref.Date, &reg, &typ, &dep, &arr, &ref.TotalMinutes, &ref.DistanceNM)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if reg.Valid {
		v := reg.String
		ref.AircraftReg = &v
	}
	if typ.Valid {
		v := typ.String
		ref.AircraftType = &v
	}
	if dep.Valid {
		v := dep.String
		ref.DepartureICAO = &v
	}
	if arr.Valid {
		v := arr.String
		ref.ArrivalICAO = &v
	}
	return &ref, nil
}

func (r *reportsRepository) BusiestDay(ctx context.Context, userID uuid.UUID, months int) (*time.Time, int, error) {
	s := newReportScope(userID, months)
	var day sql.NullTime
	var flights int
	err := r.db.QueryRowContext(ctx, `
		SELECT f.date, COUNT(*)
		FROM flights f
		WHERE f.user_id = $1`+s.filter+`
		GROUP BY f.date
		ORDER BY COUNT(*) DESC, f.date DESC
		LIMIT 1`,
		s.args...,
	).Scan(&day, &flights)
	if err != nil && err != sql.ErrNoRows {
		return nil, 0, err
	}
	if !day.Valid {
		return nil, 0, nil
	}
	d := day.Time
	return &d, flights, nil
}

func (r *reportsRepository) LastFlightDate(ctx context.Context, userID uuid.UUID) (*time.Time, error) {
	var last sql.NullTime
	if err := r.db.QueryRowContext(ctx,
		`SELECT MAX(f.date) FROM flights f WHERE f.user_id = $1 AND NOT f.is_simulator AND NOT f.is_passenger`, userID,
	).Scan(&last); err != nil {
		return nil, err
	}
	if !last.Valid {
		return nil, nil
	}
	l := last.Time
	return &l, nil
}
