package service

import "github.com/prometheus/client_golang/prometheus"

var (
	// RetentionSweepsTotal counts retention sweeps by outcome.
	//
	// Results:
	//   success — every step completed.
	//   error   — at least one step failed.
	RetentionSweepsTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "retention_sweeps_total",
			Help: "Retention sweeps by outcome.",
		},
		[]string{"result"},
	)

	// RetentionRecordsRemovedTotal counts records removed by kind.
	//
	// Kinds:
	//   session              — an ended session was deleted.
	//   token_client_details — the IP address and user agent of an unusable
	//                          token were cleared.
	//   email_event          — an email delivery event was deleted.
	RetentionRecordsRemovedTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "retention_records_removed_total",
			Help: "Operational records removed or cleared by the retention sweep.",
		},
		[]string{"kind"},
	)

	// RetentionSweepDurationSeconds tracks how long each sweep takes.
	RetentionSweepDurationSeconds = prometheus.NewHistogram(
		prometheus.HistogramOpts{
			Name:    "retention_sweep_duration_seconds",
			Help:    "Duration of each retention sweep in seconds.",
			Buckets: prometheus.DefBuckets,
		},
	)

	// RetentionLastSuccessTimestampSeconds is the Unix timestamp of the last
	// sweep in which every step completed.
	RetentionLastSuccessTimestampSeconds = prometheus.NewGauge(
		prometheus.GaugeOpts{
			Name: "retention_last_success_timestamp_seconds",
			Help: "Unix timestamp of the last fully successful retention sweep.",
		},
	)
)

func init() {
	prometheus.MustRegister(
		RetentionSweepsTotal,
		RetentionRecordsRemovedTotal,
		RetentionSweepDurationSeconds,
		RetentionLastSuccessTimestampSeconds,
	)
}
