package main

import (
	"log/slog"
	"os"
	"time"
)

// config holds the startup settings read from the environment.
type config struct {
	dbURL         string
	port          string
	jwtSecret     string
	refreshSecret string
	corsOrigin    string
	corsOrigins   []string
	adminEmail    string
}

// loadConfig reads the core settings from the environment; invalid JWT
// secrets are fatal.
func loadConfig() config {
	var cfg config
	// Local development fallback; 10s server-side statement timeout on the
	// DSN (migrations included).
	cfg.dbURL = withStatementTimeout(
		envOr("DATABASE_URL", "postgresql://localhost:5432/ninerlog?sslmode=disable"), 10*time.Second)
	cfg.port = envOr("PORT", "3000")
	cfg.jwtSecret = os.Getenv("JWT_SECRET")
	cfg.refreshSecret = os.Getenv("REFRESH_SECRET")
	if err := validateJWTSecrets(cfg.jwtSecret, cfg.refreshSecret); err != nil {
		fatal("invalid JWT configuration", "error", err)
	}
	cfg.corsOrigin = envOr("CORS_ORIGIN", "http://localhost:5173,http://localhost:80,http://192.168.148.1")
	cfg.corsOrigins = splitTrim(cfg.corsOrigin)

	// Bootstrap admin address (optional — its verified holder is always admin)
	cfg.adminEmail = os.Getenv("ADMIN_EMAIL")
	if cfg.adminEmail != "" {
		slog.Info("Bootstrap admin email configured", "email", cfg.adminEmail)
	}
	return cfg
}
