package websocket_router

import (
	"encoding/binary"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/haierkeys/fast-note-sync-service/internal/app"
	"github.com/haierkeys/fast-note-sync-service/pkg/code"
	"github.com/stretchr/testify/require"
)

func TestMalformedUploadChunksNeverAdvancePrefix(t *testing.T) {
	h := newTestWSHarness(t, 604, "p:ws c:* f:file_rw", "v1", false, 2)
	c := h.ServerConn
	handler := NewFileWSHandler(newTestAppWithServices(&app.Services{}))
	session := &FileUploadBinaryChunkSession{ID: uuid.New().String(), Vault: "v1", Path: "a.bin", Size: 11, ChunkSize: 8, TotalChunks: 2, SavePath: filepath.Join(t.TempDir(), "a.tmp"), CreatedAt: time.Now()}
	c.Server.SetSession(c.UserID(), session.ID, session)
	for _, tc := range []struct {
		index uint32
		size  int
	}{{0, 7}, {0, 9}, {0, 0}, {1, 2}, {1, 4}} {
		handler.FileUploadChunkBinary(c, makeBinaryChunkPacket(session.ID, tc.index, make([]byte, tc.size)))
		require.Zero(t, session.confirmedPrefix)
		require.Empty(t, session.uploadedChunks)
		require.NoFileExists(t, session.SavePath)
		require.Equal(t, code.ErrorInvalidParams.Code(), h.Capture.nextFrame(t, 2*time.Second).Res.Code)
	}
}

func makeBinaryChunkPacket(sessionID string, chunkIndex uint32, payload []byte) []byte {
	pkt := make([]byte, 40+len(payload))
	copy(pkt[:36], []byte(sessionID))
	binary.BigEndian.PutUint32(pkt[36:40], chunkIndex)
	copy(pkt[40:], payload)
	return pkt
}
