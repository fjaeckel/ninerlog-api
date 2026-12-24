package service

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/fjaeckel/ninerlog-api/internal/repository"
)

const (
	// OperationalRecordRetention is how long ended sessions and email delivery
	// events are kept.
	OperationalRecordRetention = 24 * time.Hour

	// RetentionSweepInterval is the time between two retention sweeps.
	RetentionSweepInterval = time.Hour
)

// RetentionService removes operational records that identify a user once they
// are older than OperationalRecordRetention.
type RetentionService struct {
	repo repository.RetentionRepository
	now  func() time.Time
}

// NewRetentionService creates the service.
func NewRetentionService(repo repository.RetentionRepository) *RetentionService {
	return &RetentionService{repo: repo, now: time.Now}
}

// Start sweeps immediately and then every RetentionSweepInterval until ctx is
// cancelled.
func (s *RetentionService) Start(ctx context.Context) {
	go func() {
		slog.Info("Retention sweeper started",
			"interval", RetentionSweepInterval.String(), "retention", OperationalRecordRetention.String())
		ticker := time.NewTicker(RetentionSweepInterval)
		defer ticker.Stop()

		for {
			if err := s.Sweep(ctx); err != nil && ctx.Err() == nil {
				slog.Warn("Retention sweep failed", "error", err)
			}
			select {
			case <-ctx.Done():
				slog.Info("Retention sweeper stopped")
				return
			case <-ticker.C:
			}
		}
	}()
}

// Sweep runs every removal step once and returns the joined errors of the
// steps that failed.
func (s *RetentionService) Sweep(ctx context.Context) error {
	start := time.Now()
	cutoff := s.now().Add(-OperationalRecordRetention)

	steps := []struct {
		kind string
		run  func(context.Context, time.Time) (int64, error)
	}{
		{"session", s.repo.DeleteSessionsEndedBefore},
		{"token_client_details", s.repo.ClearTokenClientDetailsBefore},
		{"email_event", s.repo.DeleteEmailEventsBefore},
	}

	var errs []error
	for _, step := range steps {
		n, err := step.run(ctx, cutoff)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		RetentionRecordsRemovedTotal.WithLabelValues(step.kind).Add(float64(n))
	}

	RetentionSweepDurationSeconds.Observe(time.Since(start).Seconds())
	if err := errors.Join(errs...); err != nil {
		RetentionSweepsTotal.WithLabelValues("error").Inc()
		return err
	}
	RetentionSweepsTotal.WithLabelValues("success").Inc()
	RetentionLastSuccessTimestampSeconds.SetToCurrentTime()
	return nil
}
