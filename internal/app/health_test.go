package app

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/haierkeys/fast-note-sync-service/internal/service"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

func TestShutdownClearsMarkerOnlyAfterSuccess(t *testing.T) {
	for _, cancelled := range []bool{false, true} {
		dir := t.TempDir()
		health := service.NewHealthService(dir, nil)
		require.NoError(t, health.Start())
		a := NewTestApp(&Services{HealthService: health})
		a.shutdownCh = make(chan struct{})
		ctx, cancel := context.WithCancel(context.Background())
		if cancelled {
			cancel()
		}
		err := a.Shutdown(ctx)
		cancel()
		if !cancelled {
			require.NoError(t, err)
		}
		next := service.NewHealthService(dir, nil)
		require.NoError(t, next.Start())
		if cancelled {
			require.Equal(t, "unclean_shutdown", next.Snapshot().Events[0].Type)
		} else {
			require.Empty(t, next.Snapshot().Events)
		}
	}
}

func TestHealthStateDirSkipsInMemorySQLitePaths(t *testing.T) {
	for _, dbPath := range []string{
		":memory:",
		" :MEMORY: ",
		":memory:?cache=shared",
		"file::memory:",
		"file::memory:?cache=shared",
		"file:testdb?mode=memory&cache=shared",
		"file:/tmp/ephemeral.db?cache=shared&MODE=MEMORY#frag",
	} {
		require.Empty(t, healthStateDir(dbPath), "expected empty health dir for %q", dbPath)
	}

	require.Equal(t, filepath.Join("storage", "database", "health"), healthStateDir(""))
	require.Equal(t, filepath.Join("custom", "data", "health"), healthStateDir(filepath.Join("custom", "data", "notes.sqlite3")))
	require.Equal(t, filepath.Join("custom", "data", "health"), healthStateDir(filepath.Join("custom", "data", "notes.sqlite3")+"?mode=rwc"))
}

func TestInitServicesSkipsHealthPersistenceForInMemorySQLite(t *testing.T) {
	wd := t.TempDir()
	t.Chdir(wd)

	for _, dbPath := range []string{
		":memory:",
		"file::memory:?cache=shared",
		"file:testdb?mode=memory&cache=shared",
	} {
		bindIP := false
		cfg := &AppConfig{}
		cfg.Database.Type = "sqlite"
		cfg.Database.Path = dbPath
		cfg.Security.WebGUILoginTokenBindIP = &bindIP

		svcs := initServices(cfg, &Infra{}, &Repositories{}, zap.NewNop())
		require.Nil(t, svcs.HealthService, "expected nil HealthService for %q", dbPath)

		a := NewTestApp(svcs)
		a.shutdownCh = make(chan struct{})
		require.NoError(t, a.Shutdown(context.Background()))

		_, err := os.Stat(filepath.Join(wd, "health"))
		require.ErrorIs(t, err, os.ErrNotExist)
		_, err = os.Stat(filepath.Join(wd, "health", "state.json"))
		require.ErrorIs(t, err, os.ErrNotExist)
	}
}
