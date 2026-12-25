package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/fjaeckel/ninerlog-api/internal/airports"
	"github.com/fjaeckel/ninerlog-api/internal/api/handlers"
	"github.com/fjaeckel/ninerlog-api/internal/service"
)

// startWorkers starts every background worker bound to ctx.
func startWorkers(ctx context.Context, a *app) {
	// Notification checker (NOTIFICATION_CHECK_INTERVAL, default 1h).
	a.notificationService.StartBackgroundChecker(ctx, service.GetCheckInterval())

	// Refetch the airport database on a timer (AIRPORT_REFRESH_INTERVAL,
	// default 24h). A failed refresh keeps the snapshot already in memory.
	airports.StartRefresher(ctx, airports.RefreshInterval())

	// Look up the newest published releases at startup and on a timer
	// (UPDATE_CHECK_INTERVAL, default 24h).
	a.updateChecker.Start(ctx)

	// Evict expired CSV upload sessions on a timer.
	handlers.StartImportSessionReaper(ctx, time.Minute)

	// Sweep expired idempotency records.
	a.idempotencyService.StartReaper(ctx, time.Hour)

	// Sweep deletion tombstones past the retention horizon.
	a.deletionService.StartReaper(ctx, time.Hour)

	// Remove ended sessions and old email delivery events.
	a.retentionService.Start(ctx)

	// Sweep expired WebAuthn ceremony rows.
	if a.webauthnService != nil {
		a.webauthnService.StartSessionReaper(ctx, 5*time.Minute)
	}

	// Sweep pending OIDC logins and unredeemed handoff codes.
	if a.oidcService != nil {
		a.oidcService.StartStateReaper(ctx, 5*time.Minute)
	}

	// Remind, then reap, accounts that never confirmed their address.
	if a.unverifiedAccountService != nil {
		a.unverifiedAccountService.Start(ctx)
	}

	if a.backupScheduler != nil {
		a.backupScheduler.Start(ctx)
		slog.Info("Cloud backup scheduler started")
	}
}
