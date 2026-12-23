package service

import "github.com/prometheus/client_golang/prometheus"

// ReauthAttemptsTotal counts password confirmations inside a signed-in session
// by result: "success", "invalid_password" or "locked".
var ReauthAttemptsTotal = prometheus.NewCounterVec(
	prometheus.CounterOpts{
		Name: "auth_reauth_attempts_total",
		Help: "Total number of password confirmations inside a signed-in session, by result.",
	},
	[]string{"result"},
)

func init() {
	prometheus.MustRegister(ReauthAttemptsTotal)
}
