package websocket_router

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/haierkeys/fast-note-sync-service/internal/app"
	"github.com/haierkeys/fast-note-sync-service/internal/domain"
	"github.com/haierkeys/fast-note-sync-service/internal/dto"
	v1 "github.com/haierkeys/fast-note-sync-service/internal/proto/v1"
	"github.com/haierkeys/fast-note-sync-service/internal/service"
	pkgapp "github.com/haierkeys/fast-note-sync-service/pkg/app"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

type commitStub struct {
	service.NoteService
	calls int
}

func (s *commitStub) WithClient(string, string, string) service.NoteService { return s }
func (s *commitStub) CommitNote(_ context.Context, _ int64, p *dto.NoteModifyOrCreateRequest) (*dto.NoteDTO, bool, error) {
	s.calls++
	if p.BaseHash != "absent" || s.calls > 1 {
		return nil, false, domain.ErrPrecondition
	}
	return &dto.NoteDTO{Path: p.Path, PathHash: p.PathHash, UpdatedTimestamp: 42}, true, nil
}

func TestNoteCommitWire(t *testing.T) {
	for _, pb := range []bool{false, true} {
		name := "json"
		if pb {
			name = "protobuf"
		}
		t.Run(name, func(t *testing.T) {
			stub := new(commitStub)
			a := newTestAppWithServices(&app.Services{NoteService: stub})
			h := NewNoteWSHandler(a)
			ws := newTestWSHarness(t, 517, "p:ws c:* f:note_w", "", pb, 2)
			p := &v1.NoteModifyOrCreateRequest{Vault: "v", Path: "a.md", BaseHash: "absent", ClientOpId: "dev.1", Context: "ctx"}
			raw, err := json.Marshal(p)
			if pb {
				raw, err = proto.Marshal(p)
			}
			require.NoError(t, err)
			msg := &pkgapp.WebSocketMessage{Type: NoteReceiveCommit, Data: raw}
			require.True(t, NewMessageInterceptor(a)(ws.ServerConn, msg))
			read := func(action string, success bool, reason string) {
				f := ws.Capture.nextFrame(t, 2*time.Second)
				require.Equal(t, action, f.Action)
				if pb {
					require.NotNil(t, f.PBResp)
					require.Equal(t, success, f.PBResp.Status)
					require.Equal(t, reason, f.PBResp.Details)
					var ack v1.NoteModifyAckMessage
					require.NoError(t, proto.Unmarshal(f.PBResp.Data, &ack))
					require.Equal(t, "dev.1", ack.ClientOpId)
					require.Equal(t, "a.md", ack.Path)
					if success {
						require.EqualValues(t, 42, ack.LastTime)
					}
				} else {
					require.NotNil(t, f.Res)
					require.Equal(t, success, f.Res.Status)
					if reason != "" {
						require.Equal(t, reason, f.Res.Details)
					}
					data := requireJSONDataMap(t, f)
					require.Equal(t, "dev.1", data["clientOpId"])
					require.Equal(t, "a.md", data["path"])
					if success {
						require.EqualValues(t, 42, data["lastTime"])
					}
				}
			}
			h.NoteCommit(ws.ServerConn, msg)
			read(NoteCommitAck, false, "NOTE_COMMIT_DISABLED")
			a.Config().Server.RequireNoteCommit = true
			h.NoteModify(ws.ServerConn, &pkgapp.WebSocketMessage{Type: NoteReceiveModify, Data: raw})
			read(NoteModifyAck, false, "NOTE_COMMIT_REQUIRED")
			require.Zero(t, stub.calls)
			h.NoteCommit(ws.ServerConn, msg)
			read(NoteCommitAck, true, "")
			h.NoteCommit(ws.ServerConn, msg)
			read(NoteCommitAck, false, "REVISION_CHANGED")
			denied := newTestWSHarness(t, 518, "p:ws c:* f:note_r", "", pb, 2)
			require.False(t, NewMessageInterceptor(a)(denied.ServerConn, msg))
			require.Equal(t, NoteCommitAck, denied.Capture.nextFrame(t, time.Second).Action)
			require.True(t, isVaultScopedAction(NoteReceiveCommit))
		})
	}
}
