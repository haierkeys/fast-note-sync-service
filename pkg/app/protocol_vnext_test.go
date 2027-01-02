package app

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
	"github.com/haierkeys/fast-note-sync-service/pkg/code"
	"github.com/lxzan/gws"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

type vNextTestContainer struct {
	secretKey string
	version   string
	policy    SyncProtocolPolicy
}

func (c *vNextTestContainer) Logger() *zap.Logger { return zap.NewNop() }
func (c *vNextTestContainer) SubmitTask(ctx context.Context, task func(context.Context) error) error {
	return task(ctx)
}
func (c *vNextTestContainer) SubmitTaskAsync(ctx context.Context, task func(context.Context) error) error {
	go func() { _ = task(ctx) }()
	return nil
}
func (c *vNextTestContainer) Version() VersionInfo {
	v := c.version
	if v == "" {
		v = "3.10.0"
	}
	return VersionInfo{Version: v}
}
func (c *vNextTestContainer) CheckVersion(string) CheckVersionInfo { return CheckVersionInfo{} }
func (c *vNextTestContainer) Validator() ValidatorInterface        { return nil }
func (c *vNextTestContainer) IsReturnSuccess() bool                { return true }
func (c *vNextTestContainer) GetAuthTokenKey() string              { return c.secretKey }
func (c *vNextTestContainer) IsProductionMode() bool               { return true }
func (c *vNextTestContainer) GetTokenService() any                 { return nil }
func (c *vNextTestContainer) SyncChunkNums() (int, int)            { return 100, 200 }
func (c *vNextTestContainer) PipelineWindows() (int, int)          { return 8, 4 }
func (c *vNextTestContainer) SyncProtocolPolicy() SyncProtocolPolicy {
	return c.policy
}

func TestVersionGate_CheckAndCapabilities(t *testing.T) {
	policy := SyncProtocolPolicy{
		NoteCommitEnabled:     true,
		ResourceCommitEnabled: true,
		MinClientVersion:      "3.3.0",
		MinProtocolVersion:    3,
	}

	require.Nil(t, CheckVersionGate(policy, "3.10.0", "obsidianPlugin", "3.3.0", 3, true))
	require.Nil(t, CheckVersionGate(policy, "3.10.0", "obsidianPlugin", "v3.4.1", 3, true))

	// Protocol version too old
	err := CheckVersionGate(policy, "3.10.0", "obsidianPlugin", "3.3.0", 2, true)
	require.NotNil(t, err)
	require.Equal(t, "PROTOCOL_VERSION_TOO_OLD", err.Reason)
	require.True(t, err.UpgradeRequired)
	require.Equal(t, 3, err.MinProtocolVersion)

	// Plugin version too old
	err = CheckVersionGate(policy, "3.10.0", "obsidianPlugin", "3.2.18", 3, true)
	require.NotNil(t, err)
	require.Equal(t, "CLIENT_VERSION_TOO_OLD", err.Reason)
	require.Equal(t, "3.3.0", err.MinClientVersion)
	require.Equal(t, "3.2.18", err.ClientVersion)

	// WebGUI exempt from plugin semver gate when pv satisfies MinProtocolVersion
	require.Nil(t, CheckVersionGate(policy, "3.10.0", "web", "1.0.0", 3, true))

	// Empty clientVersion deferred at auth (requireClientVersion=false), blocked at ClientInfo (true)
	require.Nil(t, CheckVersionGate(SyncProtocolPolicy{MinClientVersion: "3.3.0"}, "3.10.0", "obsidianPlugin", "", 3, false))
	err = CheckVersionGate(SyncProtocolPolicy{MinClientVersion: "3.3.0"}, "3.10.0", "obsidianPlugin", "", 3, true)
	require.NotNil(t, err)
	require.Equal(t, "CLIENT_VERSION_TOO_OLD", err.Reason)

	caps := BuildAuthCapabilities(policy)
	require.Equal(t, CurrentSyncProtocolVersion, caps["protocolVersion"])
	require.Equal(t, true, caps["clientOpId"])
	require.Equal(t, true, caps["conflictSnapshot"])
	require.Equal(t, true, caps["resourceHeads"])
	require.Equal(t, "3.3.0", caps["minClientVersion"])
	require.Equal(t, 3, caps["minProtocolVersion"])
	commitBlock, ok := caps["commitProtocol"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, true, commitBlock["enabled"])
	require.Equal(t, true, commitBlock["note"])
	require.Equal(t, true, commitBlock["resource"])
	require.Equal(t, true, commitBlock["tombstoneRevision"])
}

type vNextWSClientCapture struct {
	frames    chan string
	closeErr  error
	closed    chan struct{}
	closeOnce sync.Once
}

func (c *vNextWSClientCapture) OnOpen(*gws.Conn)                  {}
func (c *vNextWSClientCapture) OnPing(s *gws.Conn, _ []byte)      { _ = s.WritePong(nil) }
func (c *vNextWSClientCapture) OnPong(*gws.Conn, []byte)          {}
func (c *vNextWSClientCapture) OnClose(_ *gws.Conn, err error)    { c.closeErr = err; c.closeOnce.Do(func() { close(c.closed) }) }
func (c *vNextWSClientCapture) OnMessage(_ *gws.Conn, m *gws.Message) {
	defer m.Close()
	c.frames <- m.Data.String()
}

func TestWSVersionGate_AuthAndCapabilities(t *testing.T) {
	gin.SetMode(gin.TestMode)
	container := &vNextTestContainer{
		secretKey: "vnext-secret",
		version:   "3.10.0",
		policy: SyncProtocolPolicy{
			NoteCommitEnabled:     true,
			ResourceCommitEnabled: true,
			MinClientVersion:      "3.3.0",
			MinProtocolVersion:    3,
		},
	}
	wss := NewWebsocketServer(WSConfig{WriteTimeout: 5 * time.Second}, container)
	wss.UseUserVerify(func(_ *WebsocketClient, id int64) (*UserSelectEntity, error) {
		return &UserSelectEntity{UID: id, Nickname: "vnext-user"}, nil
	})
	wss.UseTokenVerify(func(context.Context, int64, int64, string, string, string, string, string, string) (string, string, error) {
		return "p:ws c:* f:*", "", nil
	})

	r := gin.New()
	r.GET("/ws", wss.Run())
	srv := httptest.NewServer(r)
	defer srv.Close()
	defer func() {
		wss.CloseAllConnections()
		wss.WaitAllClosed(3 * time.Second)
	}()

	tm := NewTokenManager(TokenConfig{SecretKey: "vnext-secret", Issuer: "test", Expiry: time.Hour})
	tok, err := tm.Generate(1, "vnext-user", "127.0.0.1", 1, "n1")
	require.NoError(t, err)

	dialAndAuth := func(query string) (string, Res, error) {
		capH := &vNextWSClientCapture{frames: make(chan string, 8), closed: make(chan struct{})}
		wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws?" + query
		conn, _, dialErr := gws.NewClient(capH, &gws.ClientOption{Addr: wsURL, RequestHeader: http.Header{}})
		require.NoError(t, dialErr)
		go conn.ReadLoop()
		t.Cleanup(func() { _ = conn.NetConn().Close() })
		require.NoError(t, conn.WriteMessage(gws.OpcodeText, []byte("Authorization|"+tok)))
		select {
		case raw := <-capH.frames:
			parts := strings.SplitN(raw, "|", 2)
			require.Len(t, parts, 2)
			var res Res
			require.NoError(t, json.Unmarshal([]byte(parts[1]), &res))
			return parts[0], res, nil
		case <-time.After(3 * time.Second):
			t.Fatal("timeout waiting for Authorization frame")
			return "", Res{}, nil
		}
	}

	// 1. Legacy pv=2 client rejected with code 316 and structured gate info
	action, res, _ := dialAndAuth("client=obsidianPlugin&clientVersion=3.2.18&pv=2&pb=0")
	require.Equal(t, "Authorization", action)
	require.False(t, res.Status)
	require.Equal(t, code.ErrorClientVersionTooOld.Code(), res.Code)
	require.Equal(t, "PROTOCOL_VERSION_TOO_OLD", res.Details)
	dataMap, ok := res.Data.(map[string]any)
	require.True(t, ok)
	require.Equal(t, true, dataMap["upgradeRequired"])
	require.Equal(t, "3.3.0", dataMap["minClientVersion"])
	require.EqualValues(t, 3, dataMap["minProtocolVersion"])

	// 2. pv=3 but plugin version 3.2.18 rejected with CLIENT_VERSION_TOO_OLD
	action, res, _ = dialAndAuth("client=obsidianPlugin&clientVersion=3.2.18&pv=3&pb=0")
	require.Equal(t, "Authorization", action)
	require.False(t, res.Status)
	require.Equal(t, code.ErrorClientVersionTooOld.Code(), res.Code)
	require.Equal(t, "CLIENT_VERSION_TOO_OLD", res.Details)

	// 3. Compatible pv=3 & clientVersion=3.3.0 accepted with full vNext capability block
	action, res, _ = dialAndAuth("client=obsidianPlugin&clientVersion=3.3.0&pv=3&pb=0")
	require.Equal(t, "Authorization", action)
	require.True(t, res.Status)
	authMap, ok := res.Data.(map[string]any)
	require.True(t, ok)
	require.EqualValues(t, 3, authMap["protocolVersion"])
	require.Equal(t, true, authMap["clientOpId"])
	require.Equal(t, true, authMap["conflictSnapshot"])
	require.Equal(t, true, authMap["resourceHeads"])
	cb, ok := authMap["commitProtocol"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, true, cb["enabled"])
	require.Equal(t, true, cb["note"])
	require.Equal(t, true, cb["resource"])
	require.Equal(t, true, cb["tombstoneRevision"])
}
