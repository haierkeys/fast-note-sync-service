package app

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestUpgradeCancelAndHandoffAreExclusive(t *testing.T) {
	for range 100 {
		var tracker UpgradeTracker
		ctx, cancel := context.WithCancel(t.Context())
		job, ok := tracker.Start("1.2.3", cancel)
		require.True(t, ok)
		tracker.Extract(job.ID)
		handedOff := make(chan bool)
		go func() { handedOff <- tracker.Handoff(job.ID, "test-binary") }()
		_, cancelled := tracker.Cancel(job.ID)
		require.NotEqual(t, cancelled, <-handedOff)
		require.Equal(t, cancelled, ctx.Err() != nil)
		cancel()
	}
}

func TestUpgradeLateNotificationCannotAffectRetry(t *testing.T) {
	var tracker UpgradeTracker
	job, ok := tracker.Start("1.0.0", func() {})
	require.True(t, ok)
	_, ok = tracker.Cancel(job.ID)
	require.True(t, ok)
	retry, ok := tracker.Start("1.0.1", func() {})
	require.True(t, ok)
	tracker.Download(job.ID, 100, 100)
	tracker.Extract(job.ID)
	tracker.Fail(job.ID, "old request stopped")
	require.False(t, tracker.Handoff(job.ID, "stale-binary"))
	require.Equal(t, retry, tracker.Snapshot())
}

func TestUpgradeCancelIdleAndClearTerminal(t *testing.T) {
	var tracker UpgradeTracker
	snap, ok := tracker.Cancel("missing")
	require.False(t, ok)
	require.Equal(t, "idle", snap.Phase)
	require.NotEmpty(t, snap.Version)

	job, ok := tracker.Start("1.2.3", func() {})
	require.True(t, ok)
	tracker.Fail(job.ID, "network timeout")
	require.Equal(t, "failed", tracker.Snapshot().Phase)

	tracker.ClearTerminal()
	require.Equal(t, "idle", tracker.Snapshot().Phase)
}
