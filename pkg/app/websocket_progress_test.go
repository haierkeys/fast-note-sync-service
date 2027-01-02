package app

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/haierkeys/fast-note-sync-service/pkg/code"
	"github.com/lxzan/gws"
	"github.com/stretchr/testify/require"
)

type testNotePayload struct {
	Path             string `json:"path"`
	Content          string `json:"content"`
	UpdatedTimestamp int64  `json:"lastTime"`
}

type testFilePayload struct {
	Path             string `json:"path"`
	Size             int64  `json:"size"`
	UpdatedTimestamp int64  `json:"lastTime"`
}

func dialAuthWSClient(t *testing.T, wsURL, query, tok string) (*gws.Conn, *testWSClientHandler, map[string]any) {
	t.Helper()
	h := newTestWSClientHandler()
	conn, _, err := gws.NewClient(h, &gws.ClientOption{Addr: wsURL + query})
	require.NoError(t, err)
	go conn.ReadLoop()
	t.Cleanup(func() { _ = conn.WriteClose(1000, nil) })

	require.NoError(t, conn.WriteMessage(gws.OpcodeText, []byte("Authorization|"+tok)))
	select {
	case raw := <-h.textCh:
		body, ok := strings.CutPrefix(raw, "Authorization|")
		require.True(t, ok, "expected Authorization reply, got %q", raw)
		var resp Res
		require.NoError(t, json.Unmarshal([]byte(body), &resp))
		data, ok := resp.Data.(map[string]any)
		require.True(t, ok)
		return conn, h, data
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for Authorization")
		return nil, nil, nil
	}
}

func TestWebsocketProgress_GranularLeastPrivilegeAndVaultScope(t *testing.T) {
	t.Setenv("FNS_SYNC_JOURNAL_DIR", t.TempDir())

	appStub := &stubAppContainer{secretKey: "ws-progress-secret"}
	tm := NewTokenManager(TokenConfig{SecretKey: appStub.secretKey})

	wss := NewWebsocketServer(WSConfig{
		GWSOption:    gws.ServerOption{ParallelEnabled: true},
		PingInterval: 25,
		PingWait:     60,
		WriteTimeout: 5 * time.Second,
	}, appStub)
	wss.UseUserVerify(func(c *WebsocketClient, uid int64) (*UserSelectEntity, error) {
		return &UserSelectEntity{UID: uid, Nickname: "alice"}, nil
	})
	// TokenID 1: vault-scoped ("VaultA") with full read perms -> syncWindow, syncReceipts, syncSequence, syncReplay all true (scoped to VaultA).
	// TokenID 2: file_r only (no note_r/config_r), vault-scoped ("VaultA") -> syncWindow=true, syncReceipts=true, syncSequence=false, syncReplay=false.
	// TokenID 3: note_r+file_r without config_r -> syncWindow=true, syncReceipts=true, syncSequence=false, syncReplay=false.
	wss.UseTokenVerify(func(ctx context.Context, uid, tokenID int64, nonce, reqClientType, reqClientName, reqClientVersion, reqUserAgent, reqIP string) (string, string, error) {
		switch tokenID {
		case 1:
			return "p:ws c:* f:note_rw,file_rw,config_rw", "VaultA", nil
		case 2:
			return "p:ws c:* f:file_r", "VaultA", nil
		case 3:
			return "p:ws c:* f:note_r,file_r", "VaultA", nil
		default:
			return "p:ws c:* f:note_w", "VaultA", nil
		}
	})

	srv, wsURL := startTestWSServer(t, wss)
	defer srv.Close()
	defer func() {
		wss.CloseAllConnections()
		wss.WaitAllClosed(3 * time.Second)
	}()

	tokVaultFull, err := tm.Generate(100, "alice", "127.0.0.1", 1, "n1")
	require.NoError(t, err)
	tokFileOnly, err := tm.Generate(100, "alice", "127.0.0.1", 2, "n2")
	require.NoError(t, err)
	tokNoConfig, err := tm.Generate(100, "alice", "127.0.0.1", 3, "n3")
	require.NoError(t, err)

	// 1. Vault-restricted token with full read perms gets all capabilities for VaultA, denied for VaultB.
	connA, hA, authA := dialAuthWSClient(t, wsURL, "", tokVaultFull)
	require.Equal(t, true, authA["syncWindow"])
	require.Equal(t, true, authA["syncReceipts"])
	require.Equal(t, true, authA["syncSequence"])
	require.Equal(t, true, authA["syncReplay"])

	// Watching disallowed VaultB must be ignored (no SyncHead, no watch state).
	require.NoError(t, connA.WriteMessage(gws.OpcodeText, []byte(`SyncWatch|{"vault":"VaultB","window":true,"sequence":true}`)))
	select {
	case msg := <-hA.textCh:
		t.Fatalf("unexpected message for disallowed VaultB: %s", msg)
	case <-time.After(150 * time.Millisecond):
	}

	// Watching allowed VaultA succeeds and returns SyncHead.
	require.NoError(t, connA.WriteMessage(gws.OpcodeText, []byte(`SyncWatch|{"vault":"VaultA","window":true,"sequence":true}`)))
	select {
	case raw := <-hA.textCh:
		require.True(t, strings.HasPrefix(raw, "SyncHead|"), "expected SyncHead, got %q", raw)
		require.Contains(t, raw, `"vault":"VaultA"`)
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for SyncHead on VaultA")
	}

	// Verify server-side NewDownloadWindow enforces vault scope.
	var clientA *WebsocketClient
	for _, cl := range wss.snapshotUserClients("100", nil) {
		if cl.getTokenID() == 1 {
			clientA = cl
		}
	}
	require.NotNil(t, clientA)
	const sessID = "12345678-1234-1234-1234-123456789012"
	require.Nil(t, clientA.NewDownloadWindow("VaultB", sessID, 16<<20, 1<<20), "disallowed vault must not open download window")
	winA := clientA.NewDownloadWindow("VaultA", sessID, 16<<20, 1<<20)
	require.NotNil(t, winA, "vault-scoped token must be able to open download window for allowed vault")
	clientA.CloseDownloadWindow(winA)

	// 2. file_r-only token gets syncWindow=true & syncReceipts=true without config_r, but NOT syncSequence/syncReplay.
	connFile, hFile, authFile := dialAuthWSClient(t, wsURL, "", tokFileOnly)
	require.Equal(t, true, authFile["syncWindow"])
	require.Equal(t, true, authFile["syncReceipts"])
	require.Equal(t, false, authFile["syncSequence"])
	require.Equal(t, false, authFile["syncReplay"])

	require.NoError(t, connFile.WriteMessage(gws.OpcodeText, []byte(`SyncWatch|{"vault":"VaultA","window":true,"sequence":true}`)))
	select {
	case msg := <-hFile.textCh:
		t.Fatalf("file_r-only token must not receive SyncHead, got %s", msg)
	case <-time.After(150 * time.Millisecond):
	}
	var clientFile *WebsocketClient
	for _, cl := range wss.snapshotUserClients("100", nil) {
		if cl.getTokenID() == 2 {
			clientFile = cl
		}
	}
	require.NotNil(t, clientFile)
	winFile := clientFile.NewDownloadWindow("VaultA", sessID, 16<<20, 1<<20)
	require.NotNil(t, winFile, "file_r-only token must be allowed to open download window")
	clientFile.CloseDownloadWindow(winFile)

	// 3. note_r+file_r token without config_r gets syncWindow=true & syncReceipts=true, NOT syncSequence.
	_, _, authNoCfg := dialAuthWSClient(t, wsURL, "", tokNoConfig)
	require.Equal(t, true, authNoCfg["syncWindow"])
	require.Equal(t, true, authNoCfg["syncReceipts"])
	require.Equal(t, false, authNoCfg["syncSequence"])
	require.Equal(t, false, authNoCfg["syncReplay"])

	// 4. Per-action receipt permission check:
	// clientA broadcasts NoteSyncModify in VaultA -> clientFile (file_r only, no note_r) must NOT receive a receipt,
	// whereas FileSyncUpdate in VaultA DOES include a receipt for clientFile!
	clientA.BroadcastResponse(code.Success.WithData(testNotePayload{
		Path: "secret.md", Content: "hi", UpdatedTimestamp: 100,
	}).WithVault("VaultA"), true, "NoteSyncModify")
	select {
	case raw := <-hFile.textCh:
		require.True(t, strings.HasPrefix(raw, "NoteSyncModify|"))
		require.NotContains(t, raw, `"receipt":`, "file_r-only client must not receive NoteSyncModify receipt")
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for NoteSyncModify")
	}

	clientA.BroadcastResponse(code.Success.WithData(testFilePayload{
		Path: "img.png", Size: 42, UpdatedTimestamp: 101,
	}).WithVault("VaultA"), true, "FileSyncUpdate")
	select {
	case raw := <-hFile.textCh:
		require.True(t, strings.HasPrefix(raw, "FileSyncUpdate|"))
		require.Contains(t, raw, `"receipt":"`, "file_r client should receive FileSyncUpdate receipt")
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for FileSyncUpdate")
	}

	// 5. Dynamic vault revocation via UpdateTokenPermissions immediately blocks download windows.
	wss.UpdateTokenPermissions(100, 2, "p:ws c:* f:file_r", "VaultOther")
	require.Nil(t, clientFile.NewDownloadWindow("VaultA", sessID, 16<<20, 1<<20), "revoked vault must be denied immediately")
}

func TestWebsocketProgress_ProtobufSafeReceipts(t *testing.T) {
	appStub := &stubAppContainer{secretKey: "ws-pb-receipt-secret"}
	tm := NewTokenManager(TokenConfig{SecretKey: appStub.secretKey})

	wss := NewWebsocketServer(WSConfig{
		GWSOption:    gws.ServerOption{ParallelEnabled: true},
		PingInterval: 25,
		PingWait:     60,
		WriteTimeout: 5 * time.Second,
	}, appStub)
	wss.ProtobufEncoder = func(action string, res *Res) ([]byte, error) {
		return []byte("pb" + action), nil
	}
	wss.UseUserVerify(func(c *WebsocketClient, uid int64) (*UserSelectEntity, error) {
		return &UserSelectEntity{UID: uid, Nickname: "bob"}, nil
	})
	wss.UseTokenVerify(func(ctx context.Context, uid, tokenID int64, nonce, reqClientType, reqClientName, reqClientVersion, reqUserAgent, reqIP string) (string, string, error) {
		return "p:ws c:* f:note_rw,file_rw,config_rw", "VaultA", nil
	})

	srv, wsURL := startTestWSServer(t, wss)
	defer srv.Close()
	defer func() {
		wss.CloseAllConnections()
		wss.WaitAllClosed(3 * time.Second)
	}()

	tok1, err := tm.Generate(200, "bob", "127.0.0.1", 10, "p1")
	require.NoError(t, err)
	tok2, err := tm.Generate(200, "bob", "127.0.0.1", 11, "p2")
	require.NoError(t, err)
	tok3, err := tm.Generate(200, "bob", "127.0.0.1", 12, "p3")
	require.NoError(t, err)
	tok4, err := tm.Generate(200, "bob", "127.0.0.1", 13, "p4")
	require.NoError(t, err)

	// Origin (PB), TargetPBDefault (PB, 3.2.x SyncWatch without receipts field),
	// TargetPBNoReceipts (PB, SyncWatch with receipts=false), TargetJSON (JSON).
	connOrigin, hOrigin, _ := dialAuthWSClient(t, wsURL, "?protocol=protobuf&pv=2&pb=1", tok1)
	connPBDefault, hPBDefault, _ := dialAuthWSClient(t, wsURL, "?protocol=protobuf&pv=2&pb=1", tok2)
	connPBNoRec, hPBNoRec, _ := dialAuthWSClient(t, wsURL, "?protocol=protobuf&pv=2&pb=1", tok3)
	connJSON, hJSON, _ := dialAuthWSClient(t, wsURL, "", tok4)

	require.NoError(t, connOrigin.WriteMessage(gws.OpcodeText, []byte(`SyncWatch|{"vault":"VaultA","window":true}`)))
	require.NoError(t, connPBDefault.WriteMessage(gws.OpcodeText, []byte(`SyncWatch|{"vault":"VaultA","window":true}`)))
	require.NoError(t, connPBNoRec.WriteMessage(gws.OpcodeText, []byte(`SyncWatch|{"vault":"VaultA","window":true,"receipts":false}`)))
	require.NoError(t, connJSON.WriteMessage(gws.OpcodeText, []byte(`SyncWatch|{"vault":"VaultA","window":true}`)))

	var originClient *WebsocketClient
	require.Eventually(t, func() bool {
		clients := wss.snapshotUserClients("200", nil)
		if len(clients) != 4 {
			return false
		}
		for _, cl := range clients {
			if !cl.receipts.watching("200", "VaultA") {
				return false
			}
			if cl.getTokenID() == 10 {
				originClient = cl
			}
		}
		return originClient != nil
	}, 2*time.Second, 10*time.Millisecond)

	// 1. Small NoteSyncModify:
	//    - TargetPBDefault (3.2.x compat) receives text frame with receipt and can ACK via SyncApplied.
	//    - TargetPBNoReceipts (receipts:false) stays pure binary Protobuf!
	//    - TargetJSON receives text frame with receipt.
	originClient.BroadcastResponse(code.Success.WithData(testNotePayload{
		Path: "small.md", Content: "short note", UpdatedTimestamp: 500,
	}).WithVault("VaultA"), true, "NoteSyncModify")

	select {
	case raw := <-hPBDefault.textCh:
		body, ok := strings.CutPrefix(raw, "NoteSyncModify|")
		require.True(t, ok)
		var env map[string]any
		require.NoError(t, json.Unmarshal([]byte(body), &env))
		token, _ := env["receipt"].(string)
		require.NotEmpty(t, token, "3.2.x PB client must still get receipt for small live note")

		// Send SyncApplied back from TargetPBDefault -> originClient receives PeerApplied confirmation.
		ackPayload, _ := json.Marshal(map[string]any{"vault": "VaultA", "receipt": token})
		require.NoError(t, connPBDefault.WriteMessage(gws.OpcodeText, append([]byte("SyncApplied|"), ackPayload...)))
		select {
		case applied := <-hOrigin.textCh:
			require.True(t, strings.HasPrefix(applied, "SyncApplied|"))
			require.Contains(t, applied, `"path":"small.md"`)
		case <-time.After(3 * time.Second):
			t.Fatal("origin did not receive SyncApplied confirmation")
		}
	case b := <-hPBDefault.binaryCh:
		t.Fatalf("expected small live note text receipt for 3.2.x PB client, got binary %q", string(b))
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for small NoteSyncModify on PBDefault")
	}

	select {
	case b := <-hPBNoRec.binaryCh:
		require.Equal(t, "pbNoteSyncModify", string(b), "receipts:false PB client must remain on binary Protobuf")
	case txt := <-hPBNoRec.textCh:
		t.Fatalf("receipts:false PB client must not be downgraded to JSON, got %q", txt)
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for binary frame on PBNoRec")
	}

	select {
	case raw := <-hJSON.textCh:
		require.Contains(t, raw, `"receipt":"`)
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for small NoteSyncModify on JSON client")
	}

	// 2. Large NoteSyncModify (> maxProtobufJSONReceiptBytes):
	//    - TargetPBDefault MUST stay on binary Protobuf (never downgraded to JSON)!
	//    - TargetPBNoReceipts stays on binary Protobuf!
	//    - TargetJSON (not using Protobuf) still gets JSON receipt!
	largeBody := strings.Repeat("x", maxProtobufJSONReceiptBytes+1024)
	originClient.BroadcastResponse(code.Success.WithData(testNotePayload{
		Path: "large.md", Content: largeBody, UpdatedTimestamp: 501,
	}).WithVault("VaultA"), true, "NoteSyncModify")

	select {
	case b := <-hPBDefault.binaryCh:
		require.Equal(t, "pbNoteSyncModify", string(b), "large live note must preserve binary Protobuf on PB socket")
	case txt := <-hPBDefault.textCh:
		t.Fatalf("large live note must not downgrade PB client to JSON, got %d bytes", len(txt))
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for large NoteSyncModify binary frame on PBDefault")
	}

	select {
	case b := <-hPBNoRec.binaryCh:
		require.Equal(t, "pbNoteSyncModify", string(b))
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for large NoteSyncModify binary frame on PBNoRec")
	}

	select {
	case raw := <-hJSON.textCh:
		require.Contains(t, raw, `"receipt":"`)
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for large NoteSyncModify on JSON client")
	}
}

func TestWebsocketProgress_SyncWatchVaultValidationAndBound(t *testing.T) {
	t.Setenv("FNS_SYNC_JOURNAL_DIR", t.TempDir())

	appStub := &stubAppContainer{secretKey: "ws-vault-validation-secret"}
	tm := NewTokenManager(TokenConfig{SecretKey: appStub.secretKey})

	wss := NewWebsocketServer(WSConfig{
		GWSOption:    gws.ServerOption{ParallelEnabled: true},
		PingInterval: 25,
		PingWait:     60,
		WriteTimeout: 5 * time.Second,
	}, appStub)
	wss.UseUserVerify(func(c *WebsocketClient, uid int64) (*UserSelectEntity, error) {
		return &UserSelectEntity{UID: uid, Nickname: "carol"}, nil
	})
	// Unrestricted vaults ("") with full permissions.
	wss.UseTokenVerify(func(ctx context.Context, uid, tokenID int64, nonce, reqClientType, reqClientName, reqClientVersion, reqUserAgent, reqIP string) (string, string, error) {
		return "p:ws c:* f:note_rw,file_rw,config_rw", "", nil
	})

	srv, wsURL := startTestWSServer(t, wss)
	defer srv.Close()
	defer func() {
		wss.CloseAllConnections()
		wss.WaitAllClosed(3 * time.Second)
	}()

	tok, err := tm.Generate(300, "carol", "127.0.0.1", 1, "v1")
	require.NoError(t, err)
	conn, h, _ := dialAuthWSClient(t, wsURL, "", tok)

	// 1. Invalid vault names must be rejected cleanly without dropping the connection or touching syncJournal.vaults.
	invalidVaults := []string{
		"",
		"   ",
		".",
		"..",
		"../escape",
		"a/b",
		`a\b`,
		"vault\x00",
	}
	for _, invalid := range invalidVaults {
		payload, err := json.Marshal(map[string]any{
			"vault":    invalid,
			"window":   true,
			"sequence": true,
		})
		require.NoError(t, err)
		require.NoError(t, conn.WriteMessage(gws.OpcodeText, append([]byte("SyncWatch|"), payload...)))
	}
	select {
	case msg := <-h.textCh:
		t.Fatalf("unexpected message for invalid vault names: %s", msg)
	case <-time.After(150 * time.Millisecond):
	}

	// 2. Valid Unicode, space, and hyphen vault names must succeed on the same connection.
	validSpecial := []string{"工作笔记 2026", "my-vault"}
	for _, v := range validSpecial {
		payload, err := json.Marshal(map[string]any{
			"vault":    v,
			"window":   true,
			"sequence": true,
		})
		require.NoError(t, err)
		require.NoError(t, conn.WriteMessage(gws.OpcodeText, append([]byte("SyncWatch|"), payload...)))
		select {
		case raw := <-h.textCh:
			require.True(t, strings.HasPrefix(raw, "SyncHead|"), "expected SyncHead for %q, got %q", v, raw)
			require.Contains(t, raw, v)
		case <-time.After(3 * time.Second):
			t.Fatalf("timed out waiting for SyncHead on valid vault %q", v)
		}
	}

	// 3. Fill remaining distinct watched vaults up to maxWatchedVaultsPerConn.
	for i := len(validSpecial); i < maxWatchedVaultsPerConn; i++ {
		v := fmt.Sprintf("vault-%03d", i)
		payload, err := json.Marshal(map[string]any{
			"vault":    v,
			"sequence": true,
		})
		require.NoError(t, err)
		require.NoError(t, conn.WriteMessage(gws.OpcodeText, append([]byte("SyncWatch|"), payload...)))
		select {
		case raw := <-h.textCh:
			require.True(t, strings.HasPrefix(raw, "SyncHead|"), "expected SyncHead for %q, got %q", v, raw)
		case <-time.After(3 * time.Second):
			t.Fatalf("timed out waiting for SyncHead on vault %q", v)
		}
	}

	// 4. Exceeding maxWatchedVaultsPerConn with a new distinct vault must be cleanly ignored (no SyncHead, connection stays open).
	overflowPayload, err := json.Marshal(map[string]any{
		"vault":    "vault-overflow",
		"sequence": true,
	})
	require.NoError(t, err)
	require.NoError(t, conn.WriteMessage(gws.OpcodeText, append([]byte("SyncWatch|"), overflowPayload...)))
	select {
	case msg := <-h.textCh:
		t.Fatalf("unexpected SyncHead beyond maxWatchedVaultsPerConn: %s", msg)
	case <-time.After(150 * time.Millisecond):
	}

	// 5. Re-watching an already-watched vault must still succeed without dropping the connection.
	rewatchPayload, err := json.Marshal(map[string]any{
		"vault":    "工作笔记 2026",
		"sequence": true,
	})
	require.NoError(t, err)
	require.NoError(t, conn.WriteMessage(gws.OpcodeText, append([]byte("SyncWatch|"), rewatchPayload...)))
	select {
	case raw := <-h.textCh:
		require.True(t, strings.HasPrefix(raw, "SyncHead|"), "expected SyncHead on re-watch, got %q", raw)
		require.Contains(t, raw, "工作笔记 2026")
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for SyncHead on re-watch")
	}

	// 6. Read-only SyncWatch on untouched vaults must not grow syncJournal.vaults in memory.
	wss.journal.mu.Lock()
	journalEntries := len(wss.journal.vaults)
	wss.journal.mu.Unlock()
	require.Equal(t, 0, journalEntries, "untouched vaults must not allocate syncJournal.vaults entries")
}
