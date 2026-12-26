package websocket_router

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/haierkeys/fast-note-sync-service/internal/app"
	v1 "github.com/haierkeys/fast-note-sync-service/internal/proto/v1"
	pkgapp "github.com/haierkeys/fast-note-sync-service/pkg/app"
	"github.com/lxzan/gws"
	"go.uber.org/zap"
	"google.golang.org/protobuf/proto"
)

type testAppContainerStub struct {
	secretKey string
}

func (s *testAppContainerStub) Logger() *zap.Logger { return zap.NewNop() }
func (s *testAppContainerStub) SubmitTask(ctx context.Context, task func(context.Context) error) error {
	return task(ctx)
}
func (s *testAppContainerStub) SubmitTaskAsync(ctx context.Context, task func(context.Context) error) error {
	go func() { _ = task(ctx) }()
	return nil
}
func (s *testAppContainerStub) Version() pkgapp.VersionInfo               { return pkgapp.VersionInfo{Version: "1.0.0"} }
func (s *testAppContainerStub) CheckVersion(string) pkgapp.CheckVersionInfo { return pkgapp.CheckVersionInfo{} }
func (s *testAppContainerStub) Validator() pkgapp.ValidatorInterface       { return nil }
func (s *testAppContainerStub) IsReturnSuccess() bool                      { return true }
func (s *testAppContainerStub) GetAuthTokenKey() string                    { return s.secretKey }
func (s *testAppContainerStub) IsProductionMode() bool                     { return true }
func (s *testAppContainerStub) GetTokenService() any                       { return nil }
func (s *testAppContainerStub) SyncChunkNums() (int, int)                  { return 10, 10 }
func (s *testAppContainerStub) PipelineWindows() (int, int)                { return 0, 0 }

type capturedWSFrame struct {
	IsBinary bool
	Action   string
	Raw      []byte
	Res      *pkgapp.Res
	PBResp   *v1.WSResponse
}

type captureClientHandler struct {
	frames chan capturedWSFrame
	closed chan struct{}
	once   sync.Once
}

func newCaptureClientHandler() *captureClientHandler {
	return &captureClientHandler{
		frames: make(chan capturedWSFrame, 256),
		closed: make(chan struct{}),
	}
}

func (h *captureClientHandler) OnOpen(*gws.Conn)                             {}
func (h *captureClientHandler) OnPing(socket *gws.Conn, _ []byte)            { _ = socket.WritePong(nil) }
func (h *captureClientHandler) OnPong(*gws.Conn, []byte)                     {}
func (h *captureClientHandler) OnClose(*gws.Conn, error)                     { h.once.Do(func() { close(h.closed) }) }
func (h *captureClientHandler) OnMessage(_ *gws.Conn, message *gws.Message) {
	defer message.Close()
	raw := make([]byte, message.Data.Len())
	copy(raw, message.Data.Bytes())

	frame := capturedWSFrame{
		IsBinary: message.Opcode == gws.OpcodeBinary,
		Raw:      raw,
	}

	if frame.IsBinary && len(raw) >= 2 && raw[0] == 'p' && raw[1] == 'b' {
		var env v1.WSMessage
		if err := proto.Unmarshal(raw[2:], &env); err == nil {
			frame.Action = env.Type
			var resp v1.WSResponse
			if err := proto.Unmarshal(env.Data, &resp); err == nil {
				frame.PBResp = &resp
			}
		}
	} else if !frame.IsBinary {
		s := string(raw)
		payload := raw
		if idx := strings.Index(s, "|"); idx != -1 {
			frame.Action = s[:idx]
			payload = raw[idx+1:]
		}
		var res pkgapp.Res
		if err := json.Unmarshal(payload, &res); err == nil {
			frame.Res = &res
		}
	}

	select {
	case h.frames <- frame:
	default:
	}
}

func (h *captureClientHandler) nextFrame(t *testing.T, timeout time.Duration) capturedWSFrame {
	t.Helper()
	select {
	case f := <-h.frames:
		return f
	case <-time.After(timeout):
		t.Fatalf("timed out waiting for WebSocket frame after %v", timeout)
		return capturedWSFrame{}
	}
}

func (h *captureClientHandler) drainFrames(wait time.Duration) []capturedWSFrame {
	var out []capturedWSFrame
	timer := time.NewTimer(wait)
	defer timer.Stop()
	for {
		select {
		case f := <-h.frames:
			out = append(out, f)
		case <-timer.C:
			return out
		}
	}
}

// testWSHarness spins up a real in-memory WebsocketServer + live gws client connection so
// handlers calling c.ToResponse / c.BroadcastResponse transmit real JSON or Protobuf frames
// that can be decoded and asserted on the client side under -race.
type testWSHarness struct {
	WSS        *pkgapp.WebsocketServer
	HTTPServer *httptest.Server
	ServerConn *pkgapp.WebsocketClient
	ClientConn *gws.Conn
	Capture    *captureClientHandler
}

func newTestWSHarness(t *testing.T, uid int64, scope, vaults string, useProtobuf bool, protoVersion int) *testWSHarness {
	t.Helper()
	gin.SetMode(gin.TestMode)

	stub := &testAppContainerStub{secretKey: "test-secret"}
	wss := pkgapp.NewWebsocketServer(pkgapp.WSConfig{
		GWSOption:    gws.ServerOption{ParallelEnabled: true},
		WriteTimeout: 5 * time.Second,
	}, stub)
	RegisterProtobufHooks(wss)

	// Capture server-side WebsocketClient right after auth
	clientReady := make(chan *pkgapp.WebsocketClient, 1)
	wss.Use("__capture", func(c *pkgapp.WebsocketClient, _ *pkgapp.WebSocketMessage) {
		select {
		case clientReady <- c:
		default:
		}
	})
	wss.UseUserVerify(func(c *pkgapp.WebsocketClient, id int64) (*pkgapp.UserSelectEntity, error) {
		return &pkgapp.UserSelectEntity{UID: id, Nickname: "tester"}, nil
	})
	wss.UseTokenVerify(func(ctx context.Context, id, tokenID int64, nonce, clientType, clientName, clientVersion, ua, ip string) (string, string, error) {
		return scope, vaults, nil
	})

	r := gin.New()
	r.GET("/ws", wss.Run())
	srv := httptest.NewServer(r)

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws?client=obsidianPlugin&clientName=TestMac&clientVersion=2.4.1"
	if useProtobuf {
		wsURL += "&protocol=protobuf"
		if protoVersion >= 2 {
			wsURL += "&pv=2&pb=1"
		}
	} else if protoVersion >= 2 {
		wsURL += "&pv=2&pb=0"
	}

	capH := newCaptureClientHandler()
	conn, _, err := gws.NewClient(capH, &gws.ClientOption{Addr: wsURL, RequestHeader: http.Header{}})
	if err != nil {
		srv.Close()
		t.Fatalf("gws.NewClient failed: %v", err)
	}
	go conn.ReadLoop()

	// Authenticate with a valid JWT token
	tm := pkgapp.NewTokenManager(pkgapp.TokenConfig{
		SecretKey: "test-secret",
		Issuer:    "test",
		Expiry:    time.Hour,
	})
	tok, err := tm.Generate(uid, "tester", "127.0.0.1", 1, "nonce-1")
	if err != nil {
		_ = conn.NetConn().Close()
		srv.Close()
		t.Fatalf("token generate failed: %v", err)
	}
	if err := conn.WriteMessage(gws.OpcodeText, []byte("Authorization|"+tok)); err != nil {
		t.Fatalf("write auth failed: %v", err)
	}
	// Consume Authorization response
	authFrame := capH.nextFrame(t, 3*time.Second)
	if authFrame.Action != "Authorization" {
		t.Fatalf("expected Authorization frame, got %q", authFrame.Action)
	}

	// If protobuf v1 (pv < 2), upgrade via ClientInfo
	if useProtobuf && protoVersion < 2 {
		ciJSON := `{"name":"TestMac","version":"2.4.1","type":"obsidianPlugin","protobuf":true}`
		if err := conn.WriteMessage(gws.OpcodeText, []byte("ClientInfo|"+ciJSON)); err != nil {
			t.Fatalf("write ClientInfo failed: %v", err)
		}
		_ = capH.nextFrame(t, 3*time.Second)
	}

	// Trigger __capture to obtain the live server-side *WebsocketClient
	if useProtobuf {
		env, _ := proto.Marshal(&v1.WSMessage{Type: "__capture"})
		frame := append([]byte{'p', 'b'}, env...)
		if err := conn.WriteMessage(gws.OpcodeBinary, frame); err != nil {
			t.Fatalf("write __capture pb failed: %v", err)
		}
	} else {
		if err := conn.WriteMessage(gws.OpcodeText, []byte("__capture|{}")); err != nil {
			t.Fatalf("write __capture text failed: %v", err)
		}
	}

	var serverClient *pkgapp.WebsocketClient
	select {
	case serverClient = <-clientReady:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for server-side WebsocketClient")
	}

	h := &testWSHarness{
		WSS:        wss,
		HTTPServer: srv,
		ServerConn: serverClient,
		ClientConn: conn,
		Capture:    capH,
	}

	t.Cleanup(func() {
		_ = conn.NetConn().Close()
		wss.CloseAllConnections()
		wss.WaitAllClosed(3 * time.Second)
		srv.Close()
	})
	return h
}

func newTestAppWithServices(svcs *app.Services) *app.App {
	a := app.NewTestApp(svcs)
	a.Config().App.SyncDownChunkNum = 50
	a.Config().App.FileChunkSize = "1KB"
	return a
}
