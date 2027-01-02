package app

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"time"

	"github.com/haierkeys/fast-note-sync-service/pkg/util"
	"go.uber.org/zap"
)

// maxProtobufJSONReceiptBytes caps the payload size eligible for a JSON text receipt
// envelope on a Protobuf-enabled socket. Because v1.WSResponse has no receipt field
// and 3.2.x clients parse receipts from text frames, small live updates (including all
// FileSyncUpdate metadata frames and typical live edits) keep 3.2.x PeerApplied receipts
// working while large NoteSyncModify/SettingSyncModify payloads stay on binary Protobuf.
const maxProtobufJSONReceiptBytes = 16 * 1024

func (w *WebsocketServer) registerProgress() {
	dir := strings.TrimSpace(os.Getenv("FNS_SYNC_JOURNAL_DIR"))
	if strings.EqualFold(dir, "off") || strings.EqualFold(dir, "disabled") {
		dir = ""
	} else if dir == "" {
		dir = strings.TrimSpace(w.config.JournalDir)
	}
	j, err := newSyncJournal(dir)
	if err != nil {
		log(LogWarn, "Sync sequence unavailable", zap.Error(err))
	}
	w.journal = j
	w.Use("SyncWatch", w.syncWatch)
	w.Use("SyncChunk", w.chunkRequest)
	w.Use("SyncApplied", w.syncApplied)
}

func (c *WebsocketClient) effectiveClientType() string {
	if ct := c.ClientType(); ct != "" {
		return ct
	}
	return c.handshakeClientType
}

func (c *WebsocketClient) hasWSPerm(perm string) bool {
	if c.getUser() == nil {
		return false
	}
	return VerifyPermissions(c.GetScope(), "ws", c.effectiveClientType(), perm)
}

// vaultAllowed enforces fail-closed vault name and scope validation.
func (c *WebsocketClient) vaultAllowed(vault string) bool {
	if !util.ValidateVaultName(vault) {
		return false
	}
	allowed := c.GetVaults()
	if allowed == "" {
		return true
	}
	return util.VerifyVaultAccess(allowed, vault)
}

// windowAllowed reports whether the connection can use parallel chunk download/upload windows.
// Vault restrictions are enforced per-request via vaultAllowed.
func (c *WebsocketClient) windowAllowed() bool {
	return c.hasWSPerm("file_r")
}

func (c *WebsocketClient) windowAllowedForVault(vault string) bool {
	return c.windowAllowed() && c.vaultAllowed(vault)
}

// receiptCapability reports whether the connection holds at least one resource read permission
// and may negotiate live write receipts (per-vault and per-action permissions are checked on use).
func (c *WebsocketClient) receiptCapability() bool {
	return c.hasWSPerm("note_r") || c.hasWSPerm("file_r") || c.hasWSPerm("config_r")
}

func (c *WebsocketClient) receiptAllowed(vault string) bool {
	return c.receiptCapability() && c.vaultAllowed(vault)
}

// sequenceCapability reports whether the connection can observe the per-vault aggregate
// revision counter (which spans notes, files, and settings in that vault).
func (c *WebsocketClient) sequenceCapability() bool {
	return c.hasWSPerm("note_r") && c.hasWSPerm("file_r") && c.hasWSPerm("config_r")
}

func (c *WebsocketClient) sequenceAllowed(vault string) bool {
	return c.sequenceCapability() && c.vaultAllowed(vault)
}

func receiptActionPerm(action string) string {
	switch action {
	case "NoteSyncModify":
		return "note_r"
	case "FileSyncUpdate":
		return "file_r"
	case "SettingSyncModify":
		return "config_r"
	default:
		return ""
	}
}

type progressRequest struct {
	Window   bool   `json:"window"`
	Replay   bool   `json:"replay"`
	Epoch    string `json:"epoch"`
	After    uint64 `json:"after"`
	Vault    string `json:"vault"`
	Sequence bool   `json:"sequence"`
	Receipts *bool  `json:"receipts,omitempty"`
	Receipt  string `json:"receipt"`
}

func (c *WebsocketClient) parseProgressRequest(msg *WebSocketMessage) (progressRequest, bool) {
	var p progressRequest
	if len(msg.Data) > 4096 || c.getUser() == nil || json.Unmarshal(msg.Data, &p) != nil || !c.vaultAllowed(p.Vault) {
		return p, false
	}
	return p, true
}

func (c *WebsocketClient) sendProgress(action, vault string, data any) {
	payload, err := json.Marshal(map[string]any{"code": 200, "status": true, "vault": vault, "data": data})
	if err == nil {
		c.sendMessage(append([]byte(action+"|"), payload...))
	}
}

func (w *WebsocketServer) syncWatch(c *WebsocketClient, msg *WebSocketMessage) {
	if c.VersionBlockedError() != nil {
		return
	}
	p, ok := c.parseProgressRequest(msg)
	if !ok {
		return
	}
	canWindow := c.windowAllowedForVault(p.Vault)
	canReceipt := c.receiptAllowed(p.Vault)
	canSequence := c.sequenceAllowed(p.Vault)
	if !canWindow && !canReceipt && !canSequence {
		return
	}
	uid := c.UserID()
	enableReceipts := canReceipt && (p.Receipts == nil || *p.Receipts)
	if !c.receipts.watchWithReceipts(uid, p.Vault, enableReceipts) {
		return
	}
	if p.Window && canWindow {
		c.windows.enable()
	}
	if !p.Sequence || w.journal == nil || !canSequence {
		return
	}
	if err := w.flushSyncJournal(uid, p.Vault); err != nil {
		log(LogWarn, "Withholding SyncHead until pending changes are durable", zap.Error(err))
		return
	}
	var head syncHead
	var err error
	if p.Replay {
		head, err = w.journal.replay(uid, p.Vault, p.Epoch, p.After)
	} else {
		head, err = w.journal.head(uid, p.Vault, false)
	}
	if err != nil {
		log(LogWarn, "Sync sequence read failed", zap.Error(err))
	} else {
		c.sendProgress("SyncHead", p.Vault, head)
	}
}

func (w *WebsocketServer) syncApplied(c *WebsocketClient, msg *WebSocketMessage) {
	p, ok := c.parseProgressRequest(msg)
	if !ok || !c.receiptAllowed(p.Vault) {
		return
	}
	uid := c.UserID()
	r, ok := c.receipts.consume(uid, p.Vault, p.Receipt, time.Now())
	if !ok {
		return
	}
	if r.perm != "" && !c.hasWSPerm(r.perm) {
		return
	}
	for _, origin := range w.snapshotUserClients(uid, c.conn) {
		if origin.TraceID == r.origin && origin.UserID() == uid &&
			origin.receipts.receiptsWatching(uid, p.Vault) &&
			origin.receiptAllowed(p.Vault) &&
			(r.perm == "" || origin.hasWSPerm(r.perm)) {
			origin.sendProgress("SyncApplied", p.Vault, map[string]string{"path": r.path, "clientName": c.ClientName()})
			return
		}
	}
}

func (w *WebsocketServer) advanceProgress(uid string, vault any, action string, payload any) {
	v, ok := vault.(string)
	if w.journal == nil || !ok || !util.ValidateVaultName(v) {
		return
	}
	switch action {
	case "NoteSyncModify", "NoteSyncDelete", "NoteSyncRename", "FileSyncUpdate", "FileSyncDelete", "FileSyncRename",
		"FolderSyncModify", "FolderSyncDelete", "FolderSyncRename", "SettingSyncModify", "SettingSyncDelete", "SettingSyncClear":
		r := syncRevision{Kind: strings.ToLower(strings.SplitN(action, "Sync", 2)[0])}
		data := reflect.Indirect(reflect.ValueOf(payload))
		if data.IsValid() && data.Kind() == reflect.Struct {
			stamp := data.FieldByName("UpdatedTimestamp")
			if stamp.IsValid() && stamp.CanInt() {
				r.Stamp = stamp.Int()
			}
		}
		if _, err := w.journal.head(uid, v, true, r); err != nil {
			log(LogWarn, "Sync counter unavailable; normal sync remains active", zap.Error(err))
		}
	}
}

// Only negotiated live writes get a recipient-specific envelope. Never accept
// a path, origin, or device name supplied in an acknowledgement.
func (c *WebsocketClient) receiptFrame(target *WebsocketClient, uid, action string, content *Res, getJSON func() []byte) []byte {
	if target == c || getJSON == nil {
		return nil
	}
	perm := receiptActionPerm(action)
	if perm == "" {
		return nil
	}
	vault, ok := any(content.Vault).(string)
	if !ok || !c.vaultAllowed(vault) || !target.vaultAllowed(vault) ||
		!c.receipts.receiptsWatching(uid, vault) || !target.receipts.receiptsWatching(uid, vault) ||
		!c.hasWSPerm(perm) || !target.hasWSPerm(perm) {
		return nil
	}
	// DTOs live in the application layer above pkg/app. Avoid re-parsing note contents.
	data := reflect.Indirect(reflect.ValueOf(content.Data))
	if !data.IsValid() || data.Kind() != reflect.Struct {
		return nil
	}
	path := data.FieldByName("Path")
	if !path.IsValid() || path.Kind() != reflect.String {
		return nil
	}
	targetUsesPB := target.UseProtobuf() && target.Server != nil && target.Server.ProtobufEncoder != nil
	if targetUsesPB {
		if body := data.FieldByName("Content"); body.IsValid() && body.Kind() == reflect.String && len(body.String()) > maxProtobufJSONReceiptBytes {
			return nil
		}
	}
	frame := getJSON()
	if len(frame) == 0 || frame[len(frame)-1] != '}' {
		return nil
	}
	if targetUsesPB && len(frame) > maxProtobufJSONReceiptBytes {
		return nil
	}
	token := target.receipts.issueWithPerm(uid, vault, c.TraceID, path.String(), perm, time.Now())
	if token == "" {
		return nil
	}
	out := make([]byte, 0, len(frame)+64)
	out = append(out, frame[:len(frame)-1]...)
	return append(out, `,"receipt":"`+token+`"}`...)
}
