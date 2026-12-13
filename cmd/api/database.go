package main

import (
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/golang-migrate/migrate/v4"
	migratepg "github.com/golang-migrate/migrate/v4/database/postgres"
	_ "github.com/golang-migrate/migrate/v4/source/file"
	_ "github.com/lib/pq"
)

// openDatabase connects to PostgreSQL, pings it and bounds the connection
// pool. Any failure is fatal.
func openDatabase(dbURL string) *sql.DB {
	slog.Info("Connecting to database...")
	db, err := sql.Open("postgres", dbURL)
	if err != nil {
		fatal("failed to connect to database", "error", err)
	}

	if err := db.Ping(); err != nil {
		fatal("failed to ping database", "error", err)
	}

	db.SetMaxOpenConns(25)
	db.SetMaxIdleConns(25)
	db.SetConnMaxLifetime(5 * time.Minute)
	db.SetConnMaxIdleTime(1 * time.Minute)

	slog.Info("Database connected")
	return db
}

// runMigrations applies pending migrations from MIGRATIONS_PATH
// (default db/migrations). Any failure is fatal.
func runMigrations(db *sql.DB) {
	migrationsPath := envOr("MIGRATIONS_PATH", "db/migrations")
	slog.Info("Running database migrations", "path", migrationsPath)
	driver, err := migratepg.WithInstance(db, &migratepg.Config{})
	if err != nil {
		fatal("failed to create migration driver", "error", err)
	}
	m, err := migrate.NewWithDatabaseInstance(
		fmt.Sprintf("file://%s", migrationsPath),
		"postgres", driver)
	if err != nil {
		fatal("failed to initialize migrations", "error", err)
	}
	if err := m.Up(); err != nil && !errors.Is(err, migrate.ErrNoChange) {
		fatal("failed to run migrations", "error", err)
	}
	slog.Info("Database migrations applied")
}
