package service

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestHealthCleanRestartAndUnexpectedExit(t *testing.T) {
	dir := t.TempDir()
	first := NewHealthService(dir, nil)
	require.NoError(t, first.Start())
	require.NoError(t, first.Start())
	require.Equal(t, "healthy", first.Snapshot().Status)
	require.NotEmpty(t, first.Snapshot().RunningSince)
	require.NoError(t, first.MarkCleanShutdown())
	require.NoError(t, first.MarkCleanShutdown())
	require.Empty(t, first.Snapshot().RunningSince)
	info, err := os.Stat(filepath.Join(dir, "state.json"))
	require.NoError(t, err)
	if runtime.GOOS != "windows" {
		require.Zero(t, info.Mode().Perm()&0o077)
	}

	second := NewHealthService(dir, nil)
	require.NoError(t, second.Start())
	require.Empty(t, second.Snapshot().Events)
	require.NotEmpty(t, second.Snapshot().LastCleanShutdownAt)
	// Simulate a terminated process with its running marker still present.
	third := NewHealthService(dir, nil)
	require.NoError(t, third.Start())
	snap := third.Snapshot()
	require.Equal(t, "risk", snap.Status)
	require.Len(t, snap.Events, 1)
	require.Equal(t, "unclean_shutdown", snap.Events[0].Type)
	require.Equal(t, "warning", snap.Events[0].Severity)
	require.NotEmpty(t, snap.Events[0].ID)
	require.NoError(t, third.MarkCleanShutdown())
	third.RecordDatabaseError()
	fourth := NewHealthService(dir, nil)
	require.NoError(t, fourth.Start())
	require.Equal(t, snap.Events, fourth.Snapshot().Events)
}

func TestHealthCorruptionClockRollbackAndPrivateDetails(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")
	require.NoError(t, os.WriteFile(path, []byte("{"), 0o600))
	svc := NewHealthService(dir, nil)
	require.NoError(t, svc.Start())
	require.Equal(t, "health_state_corrupt", svc.Snapshot().Events[0].Type)
	require.NoError(t, svc.MarkCleanShutdown())

	raw := `{"lastSeenAt":"` + time.Now().Add(time.Hour).UTC().Format(time.RFC3339) + `","events":[
		{"id":"private-pid-1234","type":"database_error","severity":"private-severity","createdAt":"2025-01-01T00:00:00Z",
		"message":"private-db-error","details":{"path":"private-path"}}]}`
	require.NoError(t, os.WriteFile(path, []byte(raw), 0o600))
	require.NoError(t, svc.Start())
	snap := svc.Snapshot()
	require.Len(t, snap.Events, 2)
	require.Equal(t, "clock_rollback", snap.Events[0].Type)
	public, err := json.Marshal(snap)
	require.NoError(t, err)
	require.NotContains(t, string(public), "private")
}

func TestHealthUnavailableAndFailedShutdownWrite(t *testing.T) {
	dir := t.TempDir()
	bad := filepath.Join(dir, "bad")
	require.NoError(t, os.WriteFile(bad, []byte("file"), 0o600))
	svc := NewHealthService(bad, nil)
	require.Error(t, svc.Start())
	svc.RecordDatabaseError()
	require.Equal(t, "unknown", svc.Snapshot().Status)
	require.False(t, svc.Snapshot().Available)
	require.NoError(t, svc.MarkCleanShutdown())

	svc = NewHealthService(dir, nil)
	require.NoError(t, svc.Start())
	path := filepath.Join(dir, "state.json")
	require.NoError(t, os.Remove(path))
	require.NoError(t, os.Mkdir(path, 0o700))
	require.Error(t, svc.MarkCleanShutdown())
	require.NotEmpty(t, svc.Snapshot().RunningSince)
	require.False(t, svc.Snapshot().Available)
	require.NoError(t, os.Remove(path))
	require.NoError(t, svc.MarkCleanShutdown())
	require.True(t, svc.Snapshot().Available)
}

func TestHealthConcurrentProbesAndBoundedHistory(t *testing.T) {
	svc := NewHealthService(t.TempDir(), nil)
	require.NoError(t, svc.Start())
	var wg sync.WaitGroup
	for range 40 {
		wg.Go(func() {
			svc.RecordDatabaseError()
			snap := svc.Snapshot()
			snap.Events[0].Type = "mutated"
		})
	}
	wg.Wait()
	snap := svc.Snapshot()
	require.Len(t, snap.Events, 1)
	require.Equal(t, "database_error", snap.Events[0].Type)
	require.Equal(t, "error", snap.Events[0].Severity)

	var state healthState
	for range 100 {
		state.add("clock_rollback", time.Now())
	}
	require.Len(t, state.Events, healthEventLimit)
}
