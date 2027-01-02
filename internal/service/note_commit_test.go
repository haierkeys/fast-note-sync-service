package service_test

import (
	"context"
	"github.com/haierkeys/fast-note-sync-service/internal/domain"
	"github.com/haierkeys/fast-note-sync-service/internal/dto"
	"github.com/haierkeys/fast-note-sync-service/internal/service"
	"github.com/haierkeys/fast-note-sync-service/pkg/util"
	"github.com/stretchr/testify/require"
	"strings"
	"testing"
)

func TestNoteCommitConcurrent(t *testing.T) {
	s, r, _ := setupNoteWriteTest(t)
	ctx := context.Background()
	req := dto.NoteModifyOrCreateRequest{Vault: "v", Path: "b.md", Content: "hello", ContentHash: util.EncodeHash32("hello"), Ctime: 1700000000000, Mtime: 1700000000000, BaseHash: "absent"}
	commit := s.(service.NoteCommitService).CommitNote
	_, _, err := commit(ctx, 1, &req)
	require.Error(t, err)
	req.ClientOpID = "my-device.1"
	type outcome struct {
		note   *dto.NoteDTO
		replay bool
		err    error
	}
	out := make(chan outcome, 8)
	for i := 0; i < cap(out); i++ {
		go func(p dto.NoteModifyOrCreateRequest) {
			note, replay, err := commit(ctx, 1, &p)
			out <- outcome{note, replay, err}
		}(req)
	}
	var written int
	var last int64
	for i := 0; i < cap(out); i++ {
		o := <-out
		require.NoError(t, o.err)
		if !o.replay {
			written++
		}
		if i > 0 {
			require.Equal(t, last, o.note.UpdatedTimestamp)
		}
		last = o.note.UpdatedTimestamp
	}
	require.Equal(t, 1, written)
	req.BaseHash, err = domain.ReadNoteRevision(last, req.Mtime, strings.NewReader(req.Content))
	require.NoError(t, err)
	for _, v := range []string{"left", "right"} {
		p := req
		p.Content, p.ContentHash, p.ClientOpID = v, util.EncodeHash32(v), v
		go func() { note, replay, err := commit(ctx, 1, &p); out <- outcome{note, replay, err} }()
	}
	a, b := <-out, <-out
	if a.err != nil {
		a, b = b, a
	}
	require.NoError(t, a.err)
	require.ErrorIs(t, b.err, domain.ErrPrecondition)
	got, err := r.GetByPathHash(ctx, util.EncodeHash32(req.Path), 1, 1)
	require.NoError(t, err)
	require.Equal(t, a.note.Content, got.Content)
	require.EqualValues(t, 2, got.Version)
}
