package websocket_router

import (
	"github.com/haierkeys/fast-note-sync-service/internal/app"
	"github.com/haierkeys/fast-note-sync-service/internal/dto"
	pkgapp "github.com/haierkeys/fast-note-sync-service/pkg/app"
	"github.com/haierkeys/fast-note-sync-service/pkg/util"
	"github.com/stretchr/testify/require"
	"os"
	"testing"
	"time"
)

func TestFileUploadSessionCreate_EvictsClosedOwnerButBlocksLiveConcurrent(t *testing.T) {
	t.Chdir(t.TempDir())
	require.NoError(t, os.MkdirAll("storage/temp", 0755))
	a := newTestAppWithServices(&app.Services{})
	a.Config().App.UploadSessionTimeout = "1d"
	a.Config().App.TempPath = "storage/temp"

	h1 := newTestWSHarness(t, 1, "p:ws c:* f:file_rw", "v", false, 2)
	fileH := NewFileWSHandler(a)
	cmd1 := &dto.NoteModifyOrCreateRequest{
		Vault: "v", Path: "big.bin", PathHash: util.EncodeHash32("big.bin"),
		ClientOpID: "op-1", BaseHash: "absent", ContentHash: "h1", Mtime: 1000, Ctime: 1000,
	}
	sess1, err := fileH.handleFileUploadSessionCreate(h1.ServerConn, "v", "big.bin", util.EncodeHash32("big.bin"), "h1", 1024, 1000, 1000, "", "op-1", cmd1)
	require.NoError(t, err)
	require.NotNil(t, sess1)

	// While h1 is still LIVE, another op-2 must still be rejected with UPLOAD_IN_PROGRESS.
	cmd2 := *cmd1
	cmd2.ClientOpID = "op-2"
	sessBlocked, err := fileH.handleFileUploadSessionCreate(h1.ServerConn, "v", "big.bin", util.EncodeHash32("big.bin"), "h1", 1024, 1000, 1000, "", "op-2", &cmd2)
	require.Nil(t, sessBlocked)
	require.Error(t, err)
	require.Contains(t, err.Error(), "UPLOAD_IN_PROGRESS")

	// Close h1 (simulating dropped WS connection), then reconnect on h2 with op-2 sharing same WSS.
	_ = h1.ClientConn.WriteClose(1000, nil)
	require.Eventually(t, func() bool {
		return h1.ServerConn.IsClosed()
	}, 2*time.Second, 20*time.Millisecond)

	// Register a fresh live connection on the same WebsocketServer (h1.WSS) via helper harness pattern:
	c2 := &pkgapp.WebsocketClient{
		Server: h1.WSS,
		User:   h1.ServerConn.User,
	}
	sess2, err := fileH.handleFileUploadSessionCreate(c2, "v", "big.bin", util.EncodeHash32("big.bin"), "h1", 1024, 1000, 1000, "", "op-2", &cmd2)
	require.NoError(t, err)
	require.NotNil(t, sess2)
	require.NotEqual(t, sess1.ID, sess2.ID)
	sess2.Cleanup()
}
