// Package service implements the business logic layer.
// Package service 实现业务逻辑层。
package service

import (
	"context"
	"testing"

	"github.com/haierkeys/fast-note-sync-service/internal/domain"
	domainmocks "github.com/haierkeys/fast-note-sync-service/internal/domain/mocks"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

// TestResolveSharedFileReference_DecodedBasenameFallback verifies that the
// cross-directory basename fallback (GetByPathLike) searches by the
// percent-decoded name, matching what buildSharePathCandidates already does
// for the exact-path lookups (#501).
// TestResolveSharedFileReference_DecodedBasenameFallback 验证跨目录按文件名回退
// 查找（GetByPathLike）使用百分号解码后的文件名，与精确路径候选的解码行为一致（#501）。
func TestResolveSharedFileReference_DecodedBasenameFallback(t *testing.T) {
	for _, tc := range []struct{ name, rawRef, likeQuery string }{
		{"encoded image", "Pasted%20image%2020261026235136.png", "Pasted image 20261026235136.png"},
		{"encoded plain attachment", "1%201.txt", "1 1.txt"},
		{"plain ref unchanged", "1 1.txt", "1 1.txt"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := new(domainmocks.MockFileRepository)
			file := &domain.File{ID: 42, Path: "attachments/" + tc.likeQuery}
			// Exact-path candidates (decoded) must not match: the file lives
			// outside the note directory, so only the basename fallback can find it.
			repo.On("GetByPath", mock.Anything, mock.Anything, int64(3), int64(2)).Return(nil, nil)
			repo.On("GetByPathLike", mock.Anything, mock.Anything, int64(3), int64(2)).Return(file, nil).Once()

			svc := &shareService{fileRepo: repo}
			got, err := svc.resolveSharedFileReference(context.Background(), 2, 3, "notes/note.md", tc.rawRef)
			require.NoError(t, err)
			require.Same(t, file, got)
			// The basename fallback must query with the decoded name.
			// 按文件名回退查找必须使用解码后的名字进行查询。
			repo.AssertCalled(t, "GetByPathLike", mock.Anything, tc.likeQuery, int64(3), int64(2))
			repo.AssertExpectations(t)
		})
	}
}

// TestResolveSharedFileReference_ExactPathImageNoFallback verifies a regular
// image stored next to the note still resolves through the exact-path lookup
// and never falls back to the basename search (no regression).
// TestResolveSharedFileReference_ExactPathImageNoFallback 验证与笔记同目录的
// 普通图片仍通过精确路径命中，不会退到按文件名查找（防回归）。
func TestResolveSharedFileReference_ExactPathImageNoFallback(t *testing.T) {
	repo := new(domainmocks.MockFileRepository)
	file := &domain.File{ID: 7, Path: "notes/pic.png"}
	repo.On("GetByPath", mock.Anything, "notes/pic.png", int64(3), int64(2)).Return(file, nil).Once()

	svc := &shareService{fileRepo: repo}
	got, err := svc.resolveSharedFileReference(context.Background(), 2, 3, "notes/note.md", "pic.png")
	require.NoError(t, err)
	require.Same(t, file, got)
	repo.AssertExpectations(t)
	repo.AssertNotCalled(t, "GetByPathLike", mock.Anything, mock.Anything, mock.Anything, mock.Anything)
}

// TestRewriteMarkdownImageLinks_PlainAttachmentBecomesLink verifies that
// Markdown image syntax pointing at a non-media attachment renders as a
// clickable download link instead of a broken <img>, while images and videos
// keep their existing output (no regression), and that the label is escaped.
// TestRewriteMarkdownImageLinks_PlainAttachmentBecomesLink 验证 Markdown 图片
// 语法指向普通附件时输出可点击的下载链接而不是坏掉的 <img>；图片与视频输出保持
// 不变（防回归）；链接文字经过 HTML 转义。
func TestRewriteMarkdownImageLinks_PlainAttachmentBecomesLink(t *testing.T) {
	fileRefs := map[string]*domain.File{
		"1%201.txt": {ID: 42, Path: "attachments/1 1.txt"},
		"pic.png":   {ID: 7, Path: "notes/pic.png"},
		"clip.mp4":  {ID: 9, Path: "notes/clip.mp4"},
	}

	t.Run("plain attachment uses alt as label", func(t *testing.T) {
		out := rewriteMarkdownImageLinks("![my notes](1%201.txt)", fileRefs, "share-token", "")
		require.Equal(t, `<a href="/api/share/file?id=42&share_token=share-token" target="_blank">📎 my notes</a>`, out)
	})

	t.Run("plain attachment falls back to file path when alt empty", func(t *testing.T) {
		out := rewriteMarkdownImageLinks("![](1%201.txt)", fileRefs, "share-token", "")
		require.Equal(t, `<a href="/api/share/file?id=42&share_token=share-token" target="_blank">📎 attachments/1 1.txt</a>`, out)
	})

	t.Run("label is HTML-escaped", func(t *testing.T) {
		out := rewriteMarkdownImageLinks("![<script>alert(1)</script>](1%201.txt)", fileRefs, "share-token", "")
		require.NotContains(t, out, "<script>")
		require.Contains(t, out, "📎 &lt;script&gt;alert(1)&lt;/script&gt;")
	})

	t.Run("image keeps markdown form", func(t *testing.T) {
		out := rewriteMarkdownImageLinks("![demo](pic.png)", fileRefs, "share-token", "")
		require.Equal(t, `![demo](/api/share/file?id=7&share_token=share-token)`, out)
	})

	t.Run("video keeps video element", func(t *testing.T) {
		out := rewriteMarkdownImageLinks("![demo](clip.mp4)", fileRefs, "share-token", "")
		require.Equal(t, `<video src="/api/share/file?id=9&share_token=share-token" controls style="max-width:100%"></video>`, out)
	})
}
