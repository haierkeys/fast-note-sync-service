package api_router

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/haierkeys/fast-note-sync-service/internal/dto"
	svcmocks "github.com/haierkeys/fast-note-sync-service/internal/service/mocks"
	"github.com/haierkeys/fast-note-sync-service/pkg/code"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestMirrorPathBucket_MatchesJSFNV1aUTF16(t *testing.T) {
	// Ground-truth outputs computed with JS FileHashManager.bucket(path) via Node.js.
	cases := []struct {
		path   string
		bucket int
	}{
		{"", 25},
		{"a.md", 11},
		{"notes/hello.md", 10},
		{"日记/测试.md", 50},
		{"📝/😀-note.md", 13},
		{"folder/👨‍👩‍👧‍👦/test.png", 49},
		{"assets/photo 2026.jpg", 28},
	}
	for _, tc := range cases {
		assert.Equal(t, tc.bucket, mirrorPathBucket(tc.path), "bucket mismatch for path %q", tc.path)
	}
}

func TestParseMirrorBuckets(t *testing.T) {
	mask, filtered, err := parseMirrorBuckets("")
	require.NoError(t, err)
	assert.False(t, filtered)
	assert.Zero(t, mask)

	mask, filtered, err = parseMirrorBuckets("0, 13, 50, 63")
	require.NoError(t, err)
	assert.True(t, filtered)
	assert.Equal(t, uint64((1<<0)|(1<<13)|(1<<50)|(1<<63)), mask)

	for _, bad := range []string{" ", ",", "1,,2", "-1", "+1", "64", "999", "abc", "1,abc"} {
		_, _, err := parseMirrorBuckets(bad)
		assert.Error(t, err, "expected invalid buckets error for %q", bad)
	}
}

type mirrorListResponse struct {
	Code int `json:"code"`
	Data struct {
		Mirror int    `json:"mirror"`
		Vault  string `json:"vault"`
		Kind   string `json:"kind"`
		Items  []struct {
			Path        string `json:"path"`
			Revision    int64  `json:"revision"`
			ContentHash string `json:"contentHash"`
			Size        int64  `json:"size"`
		} `json:"items"`
	} `json:"data"`
}

func TestNoteHandler_List_MirrorBucketsFilter(t *testing.T) {
	rows := []*dto.NoteDTO{
		{Path: "notes/hello.md", UpdatedTimestamp: 10, ContentHash: "h1", Size: 100, Action: "modify"}, // bucket 10
		{Path: "日记/测试.md", UpdatedTimestamp: 20, ContentHash: "h2", Size: 200, Action: "modify"},       // bucket 50
		{Path: "📝/😀-note.md", UpdatedTimestamp: 30, ContentHash: "h3", Size: 300, Action: "modify"},    // bucket 13
		{Path: "deleted.md", UpdatedTimestamp: 40, ContentHash: "h4", Size: 400, Action: "delete"},     // deleted
	}

	t.Run("no_buckets_returns_all_non_deleted", func(t *testing.T) {
		mockNoteSvc := new(svcmocks.MockNoteService)
		mockNoteSvc.On("ListByLastTime", mock.Anything, int64(1), mock.AnythingOfType("*dto.NoteSyncRequest")).Return(rows, nil).Once()
		handler := newTestNoteHandler(mockNoteSvc, nil)

		c, w := newNoteTestContext("GET", "/api/notes?vault=main&mirror=1", "", 1)
		handler.List(c)

		require.Equal(t, http.StatusOK, w.Code)
		var resp mirrorListResponse
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		assert.Equal(t, code.Success.Code(), resp.Code)
		assert.Equal(t, "note", resp.Data.Kind)
		assert.Len(t, resp.Data.Items, 3)
	})

	t.Run("buckets_filters_cjk_and_emoji_paths", func(t *testing.T) {
		mockNoteSvc := new(svcmocks.MockNoteService)
		mockNoteSvc.On("ListByLastTime", mock.Anything, int64(1), mock.AnythingOfType("*dto.NoteSyncRequest")).Return(rows, nil).Once()
		handler := newTestNoteHandler(mockNoteSvc, nil)

		c, w := newNoteTestContext("GET", fmt.Sprintf("/api/notes?vault=main&mirror=1&buckets=%d,%d", 50, 13), "", 1)
		handler.List(c)

		require.Equal(t, http.StatusOK, w.Code)
		var resp mirrorListResponse
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		assert.Equal(t, code.Success.Code(), resp.Code)
		require.Len(t, resp.Data.Items, 2)
		assert.Equal(t, "日记/测试.md", resp.Data.Items[0].Path)
		assert.Equal(t, "📝/😀-note.md", resp.Data.Items[1].Path)
	})

	t.Run("invalid_buckets_rejected_before_service_call", func(t *testing.T) {
		mockNoteSvc := new(svcmocks.MockNoteService)
		handler := newTestNoteHandler(mockNoteSvc, nil)

		c, w := newNoteTestContext("GET", "/api/notes?vault=main&mirror=1&buckets=64", "", 1)
		handler.List(c)

		require.Equal(t, http.StatusOK, w.Code)
		assertResponseCode(t, w, code.ErrorInvalidParams.Code())
		mockNoteSvc.AssertNotCalled(t, "ListByLastTime", mock.Anything, mock.Anything, mock.Anything)
	})
}

func TestFileHandler_List_MirrorBucketsFilter(t *testing.T) {
	rows := []*dto.FileDTO{
		{Path: "assets/photo 2026.jpg", UpdatedTimestamp: 10, ContentHash: "f1", Size: 1024, Action: "modify"},   // bucket 28
		{Path: "folder/👨‍👩‍👧‍👦/test.png", UpdatedTimestamp: 20, ContentHash: "f2", Size: 2048, Action: "modify"}, // bucket 49
		{Path: "日记/测试.md", UpdatedTimestamp: 30, ContentHash: "f3", Size: 512, Action: "modify"},                 // bucket 50
		{Path: "gone.bin", UpdatedTimestamp: 40, ContentHash: "f4", Size: 128, Action: "delete"},                 // deleted
	}

	t.Run("buckets_filters_files_by_utf16_fnv1a", func(t *testing.T) {
		mockFileSvc := new(svcmocks.MockFileService)
		mockFileSvc.On("ListByLastTime", mock.Anything, int64(1), mock.AnythingOfType("*dto.FileSyncRequest")).Return(rows, nil).Once()
		handler := newTestFileHandler(mockFileSvc)

		c, w := newFileTestContext("GET", "/api/files?vault=main&mirror=1&buckets=28,49", "", 1)
		handler.List(c)

		require.Equal(t, http.StatusOK, w.Code)
		var resp mirrorListResponse
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		assert.Equal(t, code.Success.Code(), resp.Code)
		assert.Equal(t, "file", resp.Data.Kind)
		require.Len(t, resp.Data.Items, 2)
		assert.Equal(t, "assets/photo 2026.jpg", resp.Data.Items[0].Path)
		assert.Equal(t, "folder/👨‍👩‍👧‍👦/test.png", resp.Data.Items[1].Path)
	})

	t.Run("invalid_buckets_rejected_before_service_call", func(t *testing.T) {
		mockFileSvc := new(svcmocks.MockFileService)
		handler := newTestFileHandler(mockFileSvc)

		c, w := newFileTestContext("GET", "/api/files?vault=main&mirror=1&buckets=-1", "", 1)
		handler.List(c)

		require.Equal(t, http.StatusOK, w.Code)
		assertResponseCode(t, w, code.ErrorInvalidParams.Code())
		mockFileSvc.AssertNotCalled(t, "ListByLastTime", mock.Anything, mock.Anything, mock.Anything)
	})
}
