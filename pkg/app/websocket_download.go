package app

import (
	"context"
	"encoding/json"
	"io"
)

// The legacy handler has already validated the vault and resolved its file.
func (c *WebsocketClient) NewDownloadWindow(vault, id string, size, chunk int64) *DownloadWindow {
	if !c.windowAllowedForVault(vault) || !c.receipts.watching(c.UserID(), vault) {
		return nil
	}
	return c.windows.open(vault, id, size, chunk)
}
func (c *WebsocketClient) AnnounceDownload(w *DownloadWindow, ctx string, data map[string]any) {
	data["window"] = true
	payload, _ := json.Marshal(map[string]any{"code": 200, "status": true, "vault": w.vault, "context": ctx, "data": data})
	c.sendMessage(append([]byte("FileSyncChunkDownload|"), payload...))
}
func (w *WebsocketServer) chunkRequest(c *WebsocketClient, msg *WebSocketMessage) {
	var q struct {
		Vault string `json:"vault"`
		chunkCredit
	}
	if len(msg.Data) > 4096 || json.Unmarshal(msg.Data, &q) != nil ||
		!c.windowAllowedForVault(q.Vault) ||
		!c.receipts.watching(c.UserID(), q.Vault) {
		return
	}
	c.windows.submit(q.Vault, q.chunkCredit)
}
func (c *WebsocketClient) CloseDownloadWindow(w *DownloadWindow) {
	c.windows.close(w)
}
func (c *WebsocketClient) ServeDownloadWindow(ctx context.Context, w *DownloadWindow, file io.ReaderAt, prefix string) error {
	return c.windows.run(ctx, w, file, func(packet []byte) error {
		if !c.windowAllowedForVault(w.vault) || !c.receipts.watching(c.UserID(), w.vault) {
			return context.Canceled
		}
		return c.SendBinary(prefix, packet)
	})
}
func (c *WebsocketClient) FailDownloadWindow(w *DownloadWindow) {
	c.sendProgress("SyncChunkError", w.vault, map[string]string{"session": w.id})
}

func (c *WebsocketClient) ConfirmUploadPrefix(vault, session, path, pathHash string, next, chunk int64) {
	c.windows.mu.Lock()
	enabled := c.windows.enabled
	c.windows.mu.Unlock()
	if enabled && c.windowAllowedForVault(vault) && c.receipts.watching(c.UserID(), vault) {
		c.sendProgress("SyncUploadPrefix", vault, map[string]any{"session": session, "path": path, "pathHash": pathHash, "next": next, "chunk": chunk})
	}
}
