package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type stubRetentionRepo struct {
	cutoffs    map[string]time.Time
	sessionErr error
}

func (r *stubRetentionRepo) record(kind string, before time.Time) {
	if r.cutoffs == nil {
		r.cutoffs = map[string]time.Time{}
	}
	r.cutoffs[kind] = before
}

func (r *stubRetentionRepo) DeleteSessionsEndedBefore(_ context.Context, before time.Time) (int64, error) {
	r.record("session", before)
	return 2, r.sessionErr
}

func (r *stubRetentionRepo) ClearTokenClientDetailsBefore(_ context.Context, before time.Time) (int64, error) {
	r.record("token", before)
	return 3, nil
}

func (r *stubRetentionRepo) DeleteEmailEventsBefore(_ context.Context, before time.Time) (int64, error) {
	r.record("email", before)
	return 4, nil
}

func TestRetentionService_Sweep_UsesOne24HourCutoffForEveryStep(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	repo := &stubRetentionRepo{}
	svc := NewRetentionService(repo)
	svc.now = func() time.Time { return now }
	events := testutil.ToFloat64(RetentionRecordsRemovedTotal.WithLabelValues("email_event"))

	require.NoError(t, svc.Sweep(context.Background()))

	want := now.Add(-24 * time.Hour)
	assert.Equal(t, map[string]time.Time{"session": want, "token": want, "email": want}, repo.cutoffs)
	assert.Equal(t, events+4, testutil.ToFloat64(RetentionRecordsRemovedTotal.WithLabelValues("email_event")))
	assert.Positive(t, testutil.ToFloat64(RetentionLastSuccessTimestampSeconds))
}

func TestRetentionService_Sweep_FailedStepDoesNotStopTheOthers(t *testing.T) {
	boom := errors.New("boom")
	repo := &stubRetentionRepo{sessionErr: boom}
	failures := testutil.ToFloat64(RetentionSweepsTotal.WithLabelValues("error"))
	RetentionLastSuccessTimestampSeconds.Set(0)

	err := NewRetentionService(repo).Sweep(context.Background())

	require.ErrorIs(t, err, boom)
	assert.Contains(t, repo.cutoffs, "email")
	assert.Equal(t, failures+1, testutil.ToFloat64(RetentionSweepsTotal.WithLabelValues("error")))
	assert.Zero(t, testutil.ToFloat64(RetentionLastSuccessTimestampSeconds))
}

func TestRetentionService_Start_SweepsImmediately(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	before := testutil.ToFloat64(RetentionSweepsTotal.WithLabelValues("success"))

	NewRetentionService(&stubRetentionRepo{}).Start(ctx)

	assert.Eventually(t, func() bool {
		return testutil.ToFloat64(RetentionSweepsTotal.WithLabelValues("success")) > before
	}, 2*time.Second, 10*time.Millisecond)
}
