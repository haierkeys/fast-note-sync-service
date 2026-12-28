package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/haierkeys/fast-note-sync-service/pkg/code"
	"github.com/lxzan/gws"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

type stubAppContainer struct {
	secretKey    string
	submitted    atomic.Int32
	checkVerInfo CheckVersionInfo
}

func (s *stubAppContainer) Logger() *zap.Logger { return zap.NewNop() }
func (s *stubAppContainer) SubmitTask(ctx context.Context, task func(context.Context) error) error {
	s.submitted.Add(1)
	return task(ctx)
}
func (s *stubAppContainer) SubmitTaskAsync(ctx context.Context, task func(context.Context) error) error {
	s.submitted.Add(1)
	go func() { _ = task(ctx) }()
	return nil
}
func (s *stubAppContainer) Version() VersionInfo {
	return VersionInfo{Version: "1.0.0"}
}
func (s *stubAppContainer) CheckVersion(pluginVersion string) CheckVersionInfo {
	return s.checkVerInfo
}
func (s *stubAppContainer) Validator() ValidatorInterface { return nil }
func (s *stubAppContainer) IsReturnSuccess() bool         { return true }
func (s *stubAppContainer) GetAuthTokenKey() string       { return s.secretKey }
func (s *stubAppContainer) IsProductionMode() bool        { return true }
func (s *stubAppContainer) GetTokenService() any          { return nil }
func (s *stubAppContainer) SyncChunkNums() (int, int)     { return 10, 10 }
func (s *stubAppContainer) PipelineWindows() (int, int)   { return 0, 0 }

type testWSClientHandler struct {
	textCh   chan string
	binaryCh chan []byte
	closedCh chan struct{}
	once     sync.Once
}

func newTestWSClientHandler() *testWSClientHandler {
	return &testWSClientHandler{
		textCh:   make(chan string, 64),
		binaryCh: make(chan []byte, 64),
		closedCh: make(chan struct{}),
	}
}

func (h *testWSClientHandler) OnOpen(socket *gws.Conn) {}
func (h *testWSClientHandler) OnClose(socket *gws.Conn, err error) {
	h.once.Do(func() { close(h.closedCh) })
}
func (h *testWSClientHandler) OnPing(socket *gws.Conn, payload []byte) {
	_ = socket.WritePong(nil)
}
func (h *testWSClientHandler) OnPong(socket *gws.Conn, payload []byte) {}
func (h *testWSClientHandler) OnMessage(socket *gws.Conn, message *gws.Message) {
	defer message.Close()
	if message.Opcode == gws.OpcodeBinary {
		b := make([]byte, message.Data.Len())
		copy(b, message.Data.Bytes())
		select {
		case h.binaryCh <- b:
		default:
		}
		return
	}
	select {
	case h.textCh <- message.Data.String():
	default:
	}
}

func startTestWSServer(t *testing.T, wss *WebsocketServer) (*httptest.Server, string) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/api/user/sync", wss.Run())
	srv := httptest.NewServer(r)
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/api/user/sync"
	return srv, wsURL
}

func TestWebsocket_UnauthenticatedBinaryAndMalformedFrames(t *testing.T) {
	appStub := &stubAppContainer{secretKey: "ws-secret"}
	wss := NewWebsocketServer(WSConfig{
		GWSOption:    gws.ServerOption{ParallelEnabled: true},
		WriteTimeout: 5 * time.Second,
	}, appStub)

	var binaryCalled atomic.Int32
	wss.UseBinary("00", func(c *WebsocketClient, data []byte) {
		binaryCalled.Add(1)
	})

	srv, wsURL := startTestWSServer(t, wss)
	defer srv.Close()
	defer func() {
		wss.CloseAllConnections()
		wss.WaitAllClosed(3 * time.Second)
	}()

	handler := newTestWSClientHandler()
	conn, _, err := gws.NewClient(handler, &gws.ClientOption{Addr: wsURL})
	require.NoError(t, err)
	go conn.ReadLoop()
	defer conn.WriteClose(1000, nil)

	// 1. Unauthenticated binary frame with registered prefix "00" must be rejected BEFORE worker pool
	require.NoError(t, conn.WriteMessage(gws.OpcodeBinary, []byte("00payload-data")))

	select {
	case msg := <-handler.textCh:
		require.Contains(t, msg, fmt.Sprintf(`"code":%d`, code.ErrorNotUserAuthToken.Code()))
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for ErrorNotUserAuthToken response")
	}
	require.Equal(t, int32(0), appStub.submitted.Load(), "unauthenticated binary frame must not enter worker pool")
	require.Equal(t, int32(0), binaryCalled.Load())

	const sessionID = "aeb03918-40e7-44a6-a821-93916c6343ae"
	require.NoError(t, conn.WriteMessage(gws.OpcodeBinary, []byte("00"+sessionID)))
	select {
	case raw := <-handler.textCh:
		var resp Res
		require.NoError(t, json.Unmarshal([]byte(raw), &resp))
		require.Equal(t, code.ErrorNotUserAuthToken.Code(), resp.Code)
		require.Equal(t, map[string]any{"sessionID": sessionID}, resp.Data)
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for unauthenticated upload error")
	}
	require.Zero(t, appStub.submitted.Load())

	// 2. Unauthenticated short binary frame (<2 bytes) must not panic
	require.NoError(t, conn.WriteMessage(gws.OpcodeBinary, []byte("x")))

	// 3. Unauthenticated malformed text frame (no '|') must not panic
	require.NoError(t, conn.WriteMessage(gws.OpcodeText, []byte("malformed-frame-no-pipe")))

	// 4. Unauthenticated unknown binary prefix must not panic
	require.NoError(t, conn.WriteMessage(gws.OpcodeBinary, []byte("zzpayload")))

	// Verify connection stays alive and server didn't crash
	require.NoError(t, conn.WriteMessage(gws.OpcodeText, []byte(`ClientInfo|{"name":"test","type":"web","version":"1.0.0"}`)))
	select {
	case msg := <-handler.textCh:
		require.True(t, strings.HasPrefix(msg, "ClientInfo|"), "unexpected reply: %s", msg)
	case <-time.After(3 * time.Second):
		t.Fatal("connection should remain healthy after malformed unauthenticated frames")
	}
}

func TestWebsocket_OnMessageRefreshesLastActivityAt(t *testing.T) {
	appStub := &stubAppContainer{secretKey: "ws-secret"}
	wss := NewWebsocketServer(WSConfig{
		GWSOption:    gws.ServerOption{ParallelEnabled: true},
		PingInterval: 25,
		PingWait:     60,
		WriteTimeout: 5 * time.Second,
	}, appStub)

	srv, wsURL := startTestWSServer(t, wss)
	defer srv.Close()
	defer func() {
		wss.CloseAllConnections()
		wss.WaitAllClosed(3 * time.Second)
	}()

	handler := newTestWSClientHandler()
	conn, _, err := gws.NewClient(handler, &gws.ClientOption{Addr: wsURL})
	require.NoError(t, err)
	go conn.ReadLoop()
	defer conn.WriteClose(1000, nil)

	// Wait until client is registered on server
	var serverClient *WebsocketClient
	require.Eventually(t, func() bool {
		wss.mu.RLock()
		defer wss.mu.RUnlock()
		for _, c := range wss.clients {
			serverClient = c
			return true
		}
		return false
	}, 2*time.Second, 10*time.Millisecond)

	// Backdate lastActivityAt to simulate an older timestamp
	oldTS := time.Now().Add(-30 * time.Second).Unix()
	serverClient.lastActivityAt.Store(oldTS)

	// Send any regular message (not pong) — must refresh lastActivityAt (#503, PR #484)
	require.NoError(t, conn.WriteMessage(gws.OpcodeText, []byte(`ClientInfo|{"name":"desktop","type":"desktop","version":"2.4.1"}`)))
	select {
	case <-handler.textCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for ClientInfo response")
	}

	require.Greater(t, serverClient.LastActivityAt(), oldTS, "OnMessage must refresh lastActivityAt")
}

type handshakeApp struct {
	*stubAppContainer
	client               *WebsocketClient
	negotiatedBeforeSend atomic.Bool
}

// ToResponse checks this flag before choosing the outbound frame format and writing.
func (s *handshakeApp) IsReturnSuccess() bool {
	s.negotiatedBeforeSend.Store(s.client.acceptsProtobuf() && !s.client.UseProtobuf())
	return true
}

func TestWebsocket_PublishProtobufBeforeAuthorizationTextFrame(t *testing.T) {
	stub := &handshakeApp{stubAppContainer: &stubAppContainer{secretKey: "ws-secret"}}
	wss := NewWebsocketServer(WSConfig{
		GWSOption:    gws.ServerOption{ParallelEnabled: true},
		PingInterval: 25, PingWait: 60, WriteTimeout: 5 * time.Second,
	}, stub)
	wss.UseUserVerify(func(c *WebsocketClient, uid int64) (*UserSelectEntity, error) {
		stub.client = c
		return &UserSelectEntity{UID: uid}, nil
	})
	wss.ProtobufEncoder = func(action string, res *Res) ([]byte, error) {
		return []byte("pb" + action), nil
	}
	srv, wsURL := startTestWSServer(t, wss)
	defer srv.Close()
	defer func() {
		wss.CloseAllConnections()
		wss.WaitAllClosed(3 * time.Second)
	}()
	handler := newTestWSClientHandler()
	conn, _, err := gws.NewClient(handler, &gws.ClientOption{Addr: wsURL + "?protocol=protobuf&pv=2&pb=1"})
	require.NoError(t, err)
	go conn.ReadLoop()
	defer conn.WriteClose(1000, nil)

	tm := NewTokenManager(TokenConfig{SecretKey: stub.secretKey})
	tok, err := tm.Generate(78, "alice", "127.0.0.1", 12, "nonce-pb")
	require.NoError(t, err)
	require.NoError(t, conn.WriteMessage(gws.OpcodeText, []byte("Authorization|"+tok)))
	select {
	case raw := <-handler.textCh:
		body, ok := strings.CutPrefix(raw, "Authorization|")
		require.True(t, ok)
		var resp Res
		require.NoError(t, json.Unmarshal([]byte(body), &resp))
		require.Equal(t, true, resp.Data.(map[string]any)["protobufAck"])
		require.True(t, stub.negotiatedBeforeSend.Load())
	case <-handler.binaryCh:
		t.Fatal("Authorization was sent as a binary frame")
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for Authorization")
	}
}

func TestWebsocket_DuplicateAuthorizationPrevented(t *testing.T) {
	appStub := &stubAppContainer{secretKey: "ws-secret"}
	tm := NewTokenManager(TokenConfig{SecretKey: appStub.secretKey})
	tok, err := tm.Generate(77, "alice", "127.0.0.1", 12, "nonce-dup")
	require.NoError(t, err)

	wss := NewWebsocketServer(WSConfig{
		GWSOption:    gws.ServerOption{ParallelEnabled: true},
		PingInterval: 25,
		PingWait:     60,
		WriteTimeout: 5 * time.Second,
	}, appStub)

	var verifyCalls atomic.Int32
	wss.UseUserVerify(func(c *WebsocketClient, uid int64) (*UserSelectEntity, error) {
		verifyCalls.Add(1)
		return &UserSelectEntity{UID: uid, Nickname: "alice"}, nil
	})
	wss.UseTokenVerify(func(ctx context.Context, uid, tokenID int64, nonce, reqClientType, reqClientName, reqClientVersion, reqUserAgent, reqIP string) (string, string, error) {
		require.Equal(t, "obsidian", reqClientType)
		require.Equal(t, "TestAgent/1.0", reqUserAgent)
		return "p:ws c:* f:*", "vaultA", nil
	})

	srv, wsURL := startTestWSServer(t, wss)
	defer srv.Close()
	defer func() {
		wss.CloseAllConnections()
		wss.WaitAllClosed(3 * time.Second)
	}()

	handler := newTestWSClientHandler()
	hdr := http.Header{}
	hdr.Set("x-client", "obsidian")
	hdr.Set("User-Agent", "TestAgent/1.0")
	conn, _, err := gws.NewClient(handler, &gws.ClientOption{
		Addr:          wsURL + "?client=fallback",
		RequestHeader: hdr,
	})
	require.NoError(t, err)
	go conn.ReadLoop()
	defer conn.WriteClose(1000, nil)

	// Send Authorization twice; only the first should authenticate and reply
	require.NoError(t, conn.WriteMessage(gws.OpcodeText, []byte("Authorization|"+tok)))
	select {
	case msg := <-handler.textCh:
		require.True(t, strings.HasPrefix(msg, "Authorization|"))
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for first Authorization response")
	}

	require.NoError(t, conn.WriteMessage(gws.OpcodeText, []byte("Authorization|"+tok)))
	select {
	case msg := <-handler.textCh:
		t.Fatalf("expected duplicate Authorization to be ignored, but got: %s", msg)
	case <-time.After(200 * time.Millisecond):
	}
	require.Equal(t, int32(1), verifyCalls.Load())
}

func TestWebsocket_ConcurrentHandshakesAndBroadcastToUserProtobuf(t *testing.T) {
	appStub := &stubAppContainer{secretKey: "ws-race-secret"}
	tm := NewTokenManager(TokenConfig{SecretKey: appStub.secretKey})
	tok, err := tm.Generate(501, "bob", "127.0.0.1", 88, "nonce-race")
	require.NoError(t, err)

	wss := NewWebsocketServer(WSConfig{
		GWSOption:    gws.ServerOption{ParallelEnabled: true},
		PingInterval: 25,
		PingWait:     60,
		WriteTimeout: 5 * time.Second,
	}, appStub)

	var failPB atomic.Bool
	wss.ProtobufEncoder = func(action string, res *Res) ([]byte, error) {
		if failPB.Load() {
			return nil, errors.New("simulated encode error")
		}
		return []byte("PB:" + action), nil
	}
	wss.UseUserVerify(func(c *WebsocketClient, uid int64) (*UserSelectEntity, error) {
		return &UserSelectEntity{UID: uid, Nickname: "bob"}, nil
	})
	wss.UseTokenVerify(func(ctx context.Context, uid, tokenID int64, nonce, reqClientType, reqClientName, reqClientVersion, reqUserAgent, reqIP string) (string, string, error) {
		return "p:ws c:* f:*", "", nil
	})

	srv, wsURL := startTestWSServer(t, wss)
	defer srv.Close()
	defer func() {
		wss.CloseAllConnections()
		wss.WaitAllClosed(3 * time.Second)
	}()

	const numClients = 6
	conns := make([]*gws.Conn, numClients)
	handlers := make([]*testWSClientHandler, numClients)

	// Concurrent handshakes & auth (tests single Upgrader init + no gin.Context reuse race)
	var wg sync.WaitGroup
	for i := 0; i < numClients; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			h := newTestWSClientHandler()
			handlers[idx] = h
			addr := wsURL + "?lang=en"
			if idx%2 == 0 {
				addr += "&protocol=protobuf&pv=2&pb=1"
			}
			conn, _, dialErr := gws.NewClient(h, &gws.ClientOption{Addr: addr})
			require.NoError(t, dialErr)
			conns[idx] = conn
			go conn.ReadLoop()

			require.NoError(t, conn.WriteMessage(gws.OpcodeText, []byte("Authorization|"+tok)))
			select {
			case msg := <-h.textCh:
				require.True(t, strings.HasPrefix(msg, "Authorization|"))
			case <-time.After(3 * time.Second):
				t.Errorf("client %d timed out waiting for Authorization", idx)
			}
		}(i)
	}
	wg.Wait()
	defer func() {
		for _, c := range conns {
			if c != nil {
				_ = c.WriteClose(1000, nil)
			}
		}
	}()

	// Exercise concurrent BroadcastToUser + UpdateTokenPermissions + GetClients
	var opsWg sync.WaitGroup
	opsWg.Add(3)
	go func() {
		defer opsWg.Done()
		wss.BroadcastToUser(501, code.Success.WithData("hello"), "NoteSync")
	}()
	go func() {
		defer opsWg.Done()
		wss.UpdateTokenPermissions(501, 88, "p:ws c:* f:note_r", "vault1")
	}()
	go func() {
		defer opsWg.Done()
		_ = wss.GetClients()
	}()
	opsWg.Wait()

	// Verify protobuf-enabled clients got binary frame and JSON clients got text frame
	for i := 0; i < numClients; i++ {
		if i%2 == 0 {
			select {
			case b := <-handlers[i].binaryCh:
				require.Equal(t, "PB:NoteSync", string(b))
			case <-time.After(3 * time.Second):
				t.Fatalf("pb client %d did not receive binary BroadcastToUser", i)
			}
		} else {
			select {
			case txt := <-handlers[i].textCh:
				require.True(t, strings.HasPrefix(txt, "NoteSync|"))
			case <-time.After(3 * time.Second):
				t.Fatalf("json client %d did not receive text BroadcastToUser", i)
			}
		}
	}

	// Verify Protobuf encode failure falls back to JSON text frame
	failPB.Store(true)
	wss.BroadcastToUser(501, code.Success.WithData("fallback"), "NoteSyncFallback")
	select {
	case txt := <-handlers[0].textCh:
		require.True(t, strings.HasPrefix(txt, "NoteSyncFallback|"), "expected JSON fallback on pb encode error, got %q", txt)
	case <-time.After(3 * time.Second):
		t.Fatal("pb client did not receive JSON fallback when ProtobufEncoder failed")
	}

	// Verify KickUserConnections closes all connections for uid 501
	wss.KickUserConnections(501)
	for i := 0; i < numClients; i++ {
		select {
		case <-handlers[i].closedCh:
		case <-time.After(3 * time.Second):
			t.Fatalf("client %d was not closed by KickUserConnections", i)
		}
	}
}

type testVaultSession struct {
	vault    string
	pathHash string
	cleaned  atomic.Bool
}

func (s *testVaultSession) GetVault() string    { return s.vault }
func (s *testVaultSession) GetPathHash() string { return s.pathHash }
func (s *testVaultSession) Cleanup()            { s.cleaned.Store(true) }

func TestWebsocket_VaultIsolatedSessions(t *testing.T) {
	appStub := &stubAppContainer{secretKey: "secret"}
	wss := NewWebsocketServer(WSConfig{}, appStub)

	sA := &testVaultSession{vault: "vaultA", pathHash: "same-hash"}
	sB := &testVaultSession{vault: "vaultB", pathHash: "same-hash"}
	wss.SetSession("1", "sess-a", sA)
	wss.SetSession("1", "sess-b", sB)

	require.Same(t, sA, wss.GetSessionByVaultAndPathHash("1", "vaultA", "same-hash"))
	require.Same(t, sB, wss.GetSessionByVaultAndPathHash("1", "vaultB", "same-hash"))
	require.Nil(t, wss.GetSessionByVaultAndPathHash("1", "vaultC", "same-hash"))

	wss.CleanSessionsByVaultAndPathHash("1", "vaultA", "same-hash")
	require.Nil(t, wss.GetSessionByVaultAndPathHash("1", "vaultA", "same-hash"))
	require.Same(t, sB, wss.GetSessionByVaultAndPathHash("1", "vaultB", "same-hash"))
	require.Eventually(t, func() bool { return sA.cleaned.Load() }, time.Second, 10*time.Millisecond)
	require.False(t, sB.cleaned.Load())
}
