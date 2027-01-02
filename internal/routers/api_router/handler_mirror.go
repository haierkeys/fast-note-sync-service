package api_router

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/haierkeys/fast-note-sync-service/internal/domain"
	"github.com/haierkeys/fast-note-sync-service/internal/dto"
	"github.com/haierkeys/fast-note-sync-service/internal/routers/websocket_router"
	"github.com/haierkeys/fast-note-sync-service/internal/service"
	pkgapp "github.com/haierkeys/fast-note-sync-service/pkg/app"
	"github.com/haierkeys/fast-note-sync-service/pkg/code"
	"github.com/haierkeys/fast-note-sync-service/pkg/util"
)

// The manual mirror transports one bounded item at a time. Larger files stay
// visible as protected paths so neither side can mistake them for deletions.
const mirrorMax = 32 << 20

type mirrorEntry struct {
	Path      string `json:"path"`
	Revision  string `json:"revision"`
	Digest    string `json:"digest"`
	Mtime     int64  `json:"mtime"`
	Size      int64  `json:"size"`
	Protected bool   `json:"protected,omitempty"`
	Content   []byte `json:"content,omitempty"`
}

type mirrorChange struct {
	Path        string `json:"path"`
	Base        string `json:"base"`
	Op          string `json:"op"`
	OperationID string `json:"operationId"`
	Mtime       int64  `json:"mtime"`
	Content     []byte `json:"content"`
}

func validMirrorPath(kind, path string) bool {
	if !util.ValidateSafeRelPath(path) || path != util.NormalizePath(path) {
		return false
	}
	for _, part := range strings.Split(path, "/") {
		if strings.HasPrefix(part, ".") || part == "" {
			return false
		}
	}
	return kind == "folder" || (kind == "note") == strings.HasSuffix(strings.ToLower(path), ".md")
}

// Mirror is registered under each existing REST permission prefix. Kind is
// fixed by the route, and vault is read only from the authorized query.
func (h *Handler) Mirror(kind string) gin.HandlerFunc {
	return func(c *gin.Context) {
		response := pkgapp.NewResponse(c)
		c.Header("Cache-Control", "no-store")
		vault, uid := c.Query("vault"), pkgapp.GetUID(c)
		if uid <= 0 || !util.ValidateVaultName(vault) || !util.VerifyVaultAccess(c.GetString("vaults"), vault) {
			response.ToResponse(code.ErrorAuthTokenScopeRestricted)
			return
		}
		cfg := h.App.Config()
		if cfg == nil || !cfg.Server.NoteCommitEnabled() || !cfg.Server.ResourceCommitEnabled() {
			response.ToResponse(code.ErrorInvalidParams.WithDetails("COMMIT_PROTOCOL_DISABLED"))
			return
		}
		out := gin.H{"mirror": 2, "vault": vault, "kind": kind}
		if c.Request.Method == http.MethodGet {
			path, rev := c.Query("path"), c.Query("revision")
			// Recheck each source deletion immediately before the client moves a
			// local file to trash. A missing item in an old list is insufficient.
			if c.Query("check") != "" {
				if c.Query("check") != "1" || !validMirrorPath(kind, path) || (rev != "absent" && !strings.HasPrefix(rev, "deleted:")) {
					response.ToResponse(code.ErrorInvalidParams)
					return
				}
				ctx := c.Request.Context()
				id, err := h.App.VaultService.MustGetID(ctx, uid, vault)
				if err != nil {
					response.ToResponse(code.ErrorVaultNotFound)
					return
				}
				heads, err := h.App.Dao.GetResourceHeads(ctx, uid, id, kind, []string{path})
				if err != nil || len(heads) != 1 || heads[0].Exists || heads[0].Revision != rev {
					response.ToResponse(code.ErrorSyncConflict)
					return
				}
				out["path"], out["revision"] = path, rev
				response.ToResponse(code.Success.WithData(out))
				return
			}
			if (path == "") != (rev == "") || (path != "" && (!validMirrorPath(kind, path) || kind == "folder")) {
				response.ToResponse(code.ErrorInvalidParams)
				return
			}
			items, err := h.mirrorRead(c, uid, vault, kind, path)
			if err != nil {
				response.ToResponse(code.ErrorDBQuery)
				return
			}
			if path != "" && (len(items) != 1 || items[0].Protected || items[0].Revision != rev || !strings.HasPrefix(rev, "sha256:")) {
				response.ToResponse(code.ErrorSyncConflict)
				return
			}
			out["items"] = items
			out["count"] = len(items)
		} else {
			var change mirrorChange
			dec := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, mirrorMax*4/3+8192))
			dec.DisallowUnknownFields()
			if dec.Decode(&change) != nil || dec.Decode(new(any)) != io.EOF || !validMirrorPath(kind, change.Path) ||
				len(change.Content) > mirrorMax || change.OperationID == "" || change.Base == "" ||
				(change.Op != "put" && change.Op != "delete") ||
				(change.Op == "delete" && (change.Content != nil || !strings.HasPrefix(change.Base, "sha256:"))) ||
				(change.Op == "put" && (change.Mtime <= 0 || change.Content == nil || kind == "folder" && len(change.Content) > 0 || kind == "note" && !utf8.Valid(change.Content))) {
				response.ToResponse(code.ErrorInvalidParams)
				return
			}
			if err := h.mirrorCommit(c, uid, vault, kind, change); err != nil {
				response.ToResponse(code.ErrorSyncConflict.WithDetails("MIRROR_COMMIT_FAILED"))
				return
			}
			out["operationId"] = change.OperationID
			out["path"] = change.Path
		}
		response.ToResponse(code.Success.WithData(out))
	}
}

func (h *Handler) mirrorRead(c *gin.Context, uid int64, vault, kind, path string) ([]mirrorEntry, error) {
	ctx := c.Request.Context()
	items := make([]mirrorEntry, 0)
	add := func(id int64, name, action string, last, mtime, size int64, hash string) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		item := mirrorEntry{Path: name, Mtime: mtime, Size: size}
		if id <= 0 || last <= 0 || size < 0 {
			return code.ErrorDBQuery
		}
		switch {
		case action == "delete":
			item.Revision = domain.TombstoneRevision(last)
		case !validMirrorPath(kind, name) || size > mirrorMax:
			item.Protected = true
		default:
			var body []byte
			if kind != "folder" {
				filename := filepath.Join(h.App.Dao.GetNoteFolderPath(uid, id), "content.txt")
				if kind == "file" {
					filename = filepath.Join(h.App.Dao.GetFileFolderPath(uid, id), "file.dat")
				}
				f, err := os.Open(filename)
				if err != nil {
					return err
				}
				body, err = io.ReadAll(io.LimitReader(f, mirrorMax+1))
				f.Close()
				if err != nil || int64(len(body)) != size || kind == "file" && util.EncodeHash32Bytes(body) != hash ||
					kind == "note" && (!utf8.Valid(body) || util.EncodeHash32(string(body)) != hash) {
					return code.ErrorDBQuery
				}
			}
			rev, err := domain.ReadNoteRevision(last, mtime, bytes.NewReader(body))
			if err != nil {
				return err
			}
			item.Revision = rev
			item.Digest = fmt.Sprintf("%x", sha256.Sum256(body))
			if path != "" {
				item.Content = body
			}
		}
		items = append(items, item)
		return nil
	}
	switch kind {
	case "note":
		svc := h.App.GetNoteService(h.getClientInfo(c))
		if path != "" {
			row, err := svc.Get(ctx, uid, &dto.NoteGetRequest{Vault: vault, Path: path, PathHash: util.EncodeHash32(path)})
			if err != nil || row == nil || row.Path != path {
				return nil, code.ErrorSyncConflict
			}
			if err = add(row.ID, path, row.Action, row.UpdatedTimestamp, row.Mtime, row.Size, row.ContentHash); err != nil {
				return nil, err
			}
		} else {
			rows, err := svc.ListByLastTime(ctx, uid, &dto.NoteSyncRequest{Vault: vault})
			if err != nil {
				return nil, err
			}
			for _, r := range rows {
				if err = add(r.ID, r.Path, r.Action, r.UpdatedTimestamp, r.Mtime, r.Size, r.ContentHash); err != nil {
					return nil, err
				}
			}
		}
	case "file":
		svc := h.App.GetFileService(h.getClientInfo(c))
		if path != "" {
			row, err := svc.Get(ctx, uid, &dto.FileGetRequest{Vault: vault, Path: path, PathHash: util.EncodeHash32(path)})
			if err != nil || row == nil || row.Path != path {
				return nil, code.ErrorSyncConflict
			}
			if err = add(row.ID, path, row.Action, row.UpdatedTimestamp, row.Mtime, row.Size, row.ContentHash); err != nil {
				return nil, err
			}
		} else {
			rows, err := svc.ListByLastTime(ctx, uid, &dto.FileSyncRequest{Vault: vault})
			if err != nil {
				return nil, err
			}
			for _, r := range rows {
				if err = add(r.ID, r.Path, r.Action, r.UpdatedTimestamp, r.Mtime, r.Size, r.ContentHash); err != nil {
					return nil, err
				}
			}
		}
	case "folder":
		rows, err := h.App.GetFolderService(h.getClientInfo(c)).ListByUpdatedTimestamp(ctx, uid, vault, 0)
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			if err = add(r.ID, r.Path, r.Action, r.UpdatedTimestamp, r.Mtime, 0, ""); err != nil {
				return nil, err
			}
		}
	default:
		return nil, code.ErrorInvalidParams
	}
	return items, nil
}

// All mutations go through the same revision comparison and operation log as
// WebSocket commits, including empty-directory checks and tombstone revival.
func (h *Handler) mirrorCommit(c *gin.Context, uid int64, vault, kind string, m mirrorChange) error {
	ctx := c.Request.Context()
	hash := util.EncodeHash32(m.Path)
	put := &dto.NoteModifyOrCreateRequest{Vault: vault, Path: m.Path, PathHash: hash, ClientOpID: m.OperationID, BaseHash: m.Base, Ctime: m.Mtime, Mtime: m.Mtime}
	del := &dto.StructureCommitRequest{Vault: vault, Path: m.Path, ClientOpID: m.OperationID, BaseHash: m.Base}
	permission := "note_r"
	var action websocket_router.WebSocketSendAction
	var change any
	if kind == "note" {
		svc := h.App.GetNoteService(h.getClientInfo(c))
		if m.Op == "delete" {
			s, ok := svc.(service.NoteStructureService)
			if !ok {
				return code.ErrorDBQuery
			}
			n, replay, err := s.CommitStructure(ctx, uid, del)
			if err != nil || replay {
				return err
			}
			action = websocket_router.NoteSyncDelete
			change = dto.NoteSyncDeleteMessage{Path: m.Path, PathHash: hash, Ctime: n.Ctime, Mtime: n.Mtime, Size: n.Size, UpdatedTimestamp: n.UpdatedTimestamp}
		} else {
			s, ok := svc.(service.NoteCommitService)
			if !ok {
				return code.ErrorDBQuery
			}
			put.Content = string(m.Content)
			put.ContentHash = util.EncodeHash32(put.Content)
			n, replay, err := s.CommitNote(ctx, uid, put)
			if err != nil || replay {
				return err
			}
			action = websocket_router.NoteSyncModify
			change = dto.NoteSyncModifyMessage{Path: m.Path, PathHash: hash, Ctime: n.Ctime, Mtime: n.Mtime, Content: put.Content, ContentHash: put.ContentHash, UpdatedTimestamp: n.UpdatedTimestamp, Revision: n.CommitRevision}
		}
	} else {
		var svc any
		switch kind {
		case "file":
			permission = "file_r"
			svc = h.App.GetFileService(h.getClientInfo(c))
		case "folder":
			svc = h.App.GetFolderService(h.getClientInfo(c))
		default:
			return code.ErrorInvalidParams
		}
		if m.Op == "delete" {
			s, ok := svc.(service.ResourceStructureService)
			if !ok {
				return code.ErrorDBQuery
			}
			n, err := s.CommitResourceStructure(ctx, uid, del)
			if err != nil || n.Replay {
				return err
			}
			if kind == "folder" {
				action = websocket_router.FolderSyncDelete
				change = dto.FolderSyncDeleteMessage{Path: m.Path, PathHash: hash, Ctime: n.Ctime, Mtime: n.Mtime, UpdatedTimestamp: n.LastTime}
			} else {
				action = websocket_router.FileSyncDelete
				change = dto.FileSyncDeleteMessage{Path: m.Path, PathHash: hash, Ctime: n.Ctime, Mtime: n.Mtime, Size: n.Size, UpdatedTimestamp: n.LastTime}
			}
		} else {
			s, ok := svc.(service.ResourceCommitService)
			if !ok {
				return code.ErrorDBQuery
			}
			var temp string
			if kind == "file" {
				put.Content = fmt.Sprintf("%d:%x", len(m.Content), sha256.Sum256(m.Content))
				put.ContentHash = util.EncodeHash32Bytes(m.Content)
				f, err := os.CreateTemp("storage", "mirror-*.tmp")
				if err != nil {
					return err
				}
				temp = f.Name()
				defer os.Remove(temp)
				_, err = f.Write(m.Content)
				closeErr := f.Close()
				if err != nil {
					return err
				}
				if closeErr != nil {
					return closeErr
				}
			}
			n, err := s.CommitResource(ctx, uid, put, temp)
			if err != nil || n.Replay {
				return err
			}
			if kind == "folder" {
				action = websocket_router.FolderSyncModify
				change = dto.FolderSyncModifyMessage{Path: m.Path, PathHash: hash, Ctime: m.Mtime, Mtime: m.Mtime, UpdatedTimestamp: n.LastTime, Revision: n.Revision}
			} else {
				action = websocket_router.FileSyncUpdate
				change = dto.FileSyncModifyMessage{Path: m.Path, PathHash: hash, Ctime: m.Mtime, Mtime: m.Mtime, Size: int64(len(m.Content)), ContentHash: put.ContentHash, UpdatedTimestamp: n.LastTime, Revision: n.Revision}
			}
		}
	}
	h.WSS.PublishMirrorCommit(uid, vault, permission, string(action), change)
	return nil
}
