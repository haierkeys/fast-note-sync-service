package api_router

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/haierkeys/fast-note-sync-service/internal/app"
	"github.com/haierkeys/fast-note-sync-service/pkg/code"
	"github.com/stretchr/testify/require"
)

type upgradeTransport func(*http.Request) (*http.Response, error)

func (f upgradeTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func upgradeRequest(t *testing.T, h *AdminControlHandler, suffix string, uid int64, want *code.Code) app.UpgradeProgress {
	t.Helper()
	method, handle := http.MethodGet, h.Upgrade
	switch {
	case suffix == "/status":
		handle = h.UpgradeStatus
	case suffix[0] == '/':
		method, handle = http.MethodPost, h.CancelUpgrade
	}
	c, w := newAdminTestContext(method, "/api/admin/upgrade"+suffix, "", uid)
	handle(c)
	assertResponseCode(t, w, want.Code())
	var result struct {
		Data app.UpgradeProgress `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
	return result.Data
}

func TestUpgradeProgressAndCancelAcrossClients(t *testing.T) {
	h, a, _ := newTestAdminHandler()
	a.Config().App.TempPath = t.TempDir()
	peer := NewAdminControlHandler(a, nil)
	stopped := make(chan struct{})
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "512")
		_, _ = w.Write([]byte("half"))
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
			close(stopped)
		case <-time.After(3 * time.Second):
		}
	}))
	defer source.Close()
	h.upgradeClient = &http.Client{Transport: upgradeTransport(func(r *http.Request) (*http.Response, error) {
		req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, source.URL, nil)
		if err != nil {
			return nil, err
		}
		return source.Client().Transport.RoundTrip(req)
	})}
	idle := upgradeRequest(t, h, "/status", 1, code.Success)
	require.Equal(t, "idle", idle.Phase)
	require.NotEmpty(t, idle.Version)
	require.Equal(t, "current", upgradeRequest(t, h, "?version=latest", 1, code.Success).Phase)
	job := upgradeRequest(t, h, "?version=v9.9.9", 1, code.Success)
	require.NotEmpty(t, job.ID)
	require.Equal(t, "preparing", job.Phase)
	require.Equal(t, "9.9.9", job.Version)
	require.Eventually(t, func() bool { return a.Upgrades.Snapshot().Downloaded == 4 }, time.Second, time.Millisecond)
	upgradeRequest(t, peer, "/status", 2, code.ErrorUserIsNotAdmin)
	upgradeRequest(t, peer, "/cancel?id="+job.ID, 2, code.ErrorUserIsNotAdmin)
	upgradeRequest(t, peer, "/cancel?id=stale", 1, code.Failed)
	upgradeRequest(t, peer, "?version=v9.9.9", 1, code.Failed)
	state := upgradeRequest(t, peer, "/status", 1, code.Success)
	require.Equal(t, job.ID, state.ID)
	require.Equal(t, "downloading", state.Phase)
	require.True(t, state.Cancellable)
	require.EqualValues(t, 512, state.Total)
	require.EqualValues(t, 4, state.Downloaded)
	cancelled := upgradeRequest(t, peer, "/cancel?id="+state.ID, 1, code.Success)
	require.Equal(t, "cancelled", cancelled.Phase)
	require.False(t, cancelled.Cancellable)
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("download connection still open")
	}
	require.Eventually(t, func() bool {
		_, err := os.Stat(filepath.Join(a.Config().App.TempPath, "upgrade", job.ID))
		return os.IsNotExist(err)
	}, time.Second, time.Millisecond)
	require.Equal(t, cancelled, upgradeRequest(t, h, "/status", 1, code.Success))
	// Calling ?version=latest when already up to date clears stale terminal state back to idle.
	require.Equal(t, "current", upgradeRequest(t, h, "?version=latest", 1, code.Success).Phase)
	require.Equal(t, "idle", upgradeRequest(t, h, "/status", 1, code.Success).Phase)
}

func TestUpgradeRestartAndRetry(t *testing.T) {
	h, a, _ := newTestAdminHandler()
	a.Config().App.TempPath = t.TempDir()
	a.UpgradeSignal = make(chan string, 1)
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tarball := tar.NewWriter(gz)
	name := "fast-note-sync-service"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	require.NoError(t, tarball.WriteHeader(&tar.Header{Name: name, Size: 4, Mode: 0700}))
	_, err := tarball.Write([]byte("test"))
	require.NoError(t, err)
	require.NoError(t, tarball.Close())
	require.NoError(t, gz.Close())
	h.upgradeClient = &http.Client{Transport: upgradeTransport(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, ContentLength: -1, Body: io.NopCloser(bytes.NewReader(buf.Bytes()))}, nil
	})}
	job := upgradeRequest(t, h, "?version=9.9.9", 1, code.Success)
	select {
	case path := <-a.UpgradeSignal:
		status := upgradeRequest(t, h, "/status", 1, code.Success)
		require.Equal(t, "restarting", status.Phase)
		require.False(t, status.Cancellable)
		require.Zero(t, status.Total)
		require.EqualValues(t, buf.Len(), status.Downloaded)
		upgradeRequest(t, h, "/cancel?id="+job.ID, 1, code.Failed)
		require.FileExists(t, path)
		a.Upgrades.ReplacementFailed(path)
		require.NoFileExists(t, path)
		require.Equal(t, "failed", upgradeRequest(t, h, "/status", 1, code.Success).Phase)
	case <-time.After(time.Second):
		t.Fatalf("no restart signal: %+v", a.Upgrades.Snapshot())
	}
	h.upgradeClient = &http.Client{Transport: upgradeTransport(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 404, Body: http.NoBody}, nil
	})}
	retry := upgradeRequest(t, h, "?version=9.9.9", 1, code.Success)
	require.NotEqual(t, job.ID, retry.ID)
	upgradeRequest(t, h, "/cancel?id="+job.ID, 1, code.Failed)
	require.Eventually(t, func() bool {
		_, err := os.Stat(filepath.Join(a.Config().App.TempPath, "upgrade", retry.ID))
		return os.IsNotExist(err)
	}, time.Second, time.Millisecond)
	require.Equal(t, "failed", a.Upgrades.Snapshot().Phase)
	require.Equal(t, "Upgrade download failed", a.Upgrades.Snapshot().Message)
}
