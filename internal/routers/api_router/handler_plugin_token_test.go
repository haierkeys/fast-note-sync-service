package api_router

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/haierkeys/fast-note-sync-service/internal/app"
	"github.com/haierkeys/fast-note-sync-service/internal/domain"
	"github.com/haierkeys/fast-note-sync-service/internal/dto"
	"github.com/haierkeys/fast-note-sync-service/internal/service"
	pkgapp "github.com/haierkeys/fast-note-sync-service/pkg/app"
	"github.com/haierkeys/fast-note-sync-service/pkg/code"
	"github.com/haierkeys/fast-note-sync-service/pkg/timex"
	"github.com/lxzan/gws"
	"github.com/stretchr/testify/require"
)

type pluginTokenUpdateCall struct {
	uid     int64
	tokenID int64
	params  dto.TokenUpdateRequest
}

type pluginTokenRevokeCall struct {
	uid     int64
	tokenID int64
}

type pluginTokenListLogsCall struct {
	uid      int64
	tokenID  int64
	page     int
	pageSize int
}

type pluginTokenFixture struct {
	service.TokenService
	tokens        map[int64]*domain.AuthToken
	listTokens    []*dto.TokenResponse
	listErr       error
	recentClients map[int64][]string
	recentErr     error
	updateCalls   []pluginTokenUpdateCall
	updateErr     error
	revokeCalls   []pluginTokenRevokeCall
	revokeErr     error
	logs          []*dto.TokenLogResponse
	totalLogs     int64
	logsErr       error
	listLogsCalls []pluginTokenListLogsCall
}

func (s *pluginTokenFixture) SetSyncHandler(func(uid int64, tokenID int64, scope string, kick bool)) {
}

func (s *pluginTokenFixture) GetActiveToken(_ context.Context, uid, id int64) (*domain.AuthToken, error) {
	return s.tokens[id], nil
}

func (s *pluginTokenFixture) ListByUser(_ context.Context, _ int64) ([]*dto.TokenResponse, error) {
	return s.listTokens, s.listErr
}

func (s *pluginTokenFixture) GetRecentClients(_ context.Context, _ int64, _ time.Duration) (map[int64][]string, error) {
	return s.recentClients, s.recentErr
}

func (s *pluginTokenFixture) Update(_ context.Context, uid int64, tokenID int64, params *dto.TokenUpdateRequest) error {
	s.updateCalls = append(s.updateCalls, pluginTokenUpdateCall{
		uid:     uid,
		tokenID: tokenID,
		params:  *params,
	})
	return s.updateErr
}

func (s *pluginTokenFixture) Revoke(_ context.Context, uid int64, tokenID int64) error {
	s.revokeCalls = append(s.revokeCalls, pluginTokenRevokeCall{
		uid:     uid,
		tokenID: tokenID,
	})
	return s.revokeErr
}

func (s *pluginTokenFixture) ListLogs(_ context.Context, uid, tokenID int64, page, pageSize int) ([]*dto.TokenLogResponse, int64, error) {
	s.listLogsCalls = append(s.listLogsCalls, pluginTokenListLogsCall{
		uid:      uid,
		tokenID:  tokenID,
		page:     page,
		pageSize: pageSize,
	})
	return s.logs, s.totalLogs, s.logsErr
}

type pluginTokenWSEvents struct {
	gws.BuiltinEventHandler
	messages chan string
}

func (e *pluginTokenWSEvents) OnMessage(_ *gws.Conn, msg *gws.Message) {
	defer msg.Close()
	e.messages <- msg.Data.String()
}

type pluginTokenHijackWriter struct {
	*httptest.ResponseRecorder
	conn net.Conn
}

func (w *pluginTokenHijackWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	return w.conn, bufio.NewReadWriter(bufio.NewReader(w.conn), bufio.NewWriter(w.conn)), nil
}

func attachActivePluginWSClient(t *testing.T, testApp *app.App, wss *pkgapp.WebsocketServer, uid, tokenID int64, clientName string) {
	t.Helper()
	serverConn, peerConn := net.Pipe()
	t.Cleanup(func() {
		_ = serverConn.Close()
		_ = peerConn.Close()
	})

	ready := make(chan *pkgapp.WebsocketClient, 1)
	wss.UseWithoutAuth("AttachPluginTokenClient", func(c *pkgapp.WebsocketClient, _ *pkgapp.WebSocketMessage) {
		c.User = &pkgapp.UserEntity{
			ID:  strconv.FormatInt(uid, 10),
			UID: uid,
		}
		c.TokenID = tokenID
		wss.AddUserClient(c)
		wss.ClientInfo(c, &pkgapp.WebSocketMessage{
			Type: "ClientInfo",
			Data: []byte(`{"name":"` + clientName + `","type":"obsidianPlugin","version":"1.0.0"}`),
		})
		ready <- c
	})

	upgradeDone := make(chan error, 1)
	go func() {
		req, err := http.ReadRequest(bufio.NewReader(serverConn))
		if err == nil {
			ctx, _ := gin.CreateTestContext(&pluginTokenHijackWriter{httptest.NewRecorder(), serverConn})
			ctx.Request = req
			wss.Run()(ctx)
		}
		upgradeDone <- err
	}()

	events := &pluginTokenWSEvents{messages: make(chan string, 8)}
	peer, _, err := gws.NewClientFromConn(events, &gws.ClientOption{Addr: "ws://plugin-token.test/sync"}, peerConn)
	require.NoError(t, err)
	require.NoError(t, <-upgradeDone)
	go peer.ReadLoop()

	require.NoError(t, peer.WriteMessage(gws.OpcodeText, []byte("AttachPluginTokenClient|{}")))
	select {
	case c := <-ready:
		t.Cleanup(func() {
			c.WsCancel()
			_ = peerConn.Close()
			_ = serverConn.Close()
			wss.WaitAllClosed(time.Second)
		})
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for active test WS client")
	}
}

func newPluginTokenRouter(h *PluginTokenHandler, uid, tokenID int64) *gin.Engine {
	r := gin.New()
	r.Use(func(c *gin.Context) {
		if uid > 0 || tokenID > 0 {
			c.Set("user_token", &pkgapp.UserEntity{UID: uid, TokenID: tokenID})
		}
		c.Next()
	})
	r.GET("/api/plugin/tokens", h.List)
	r.PUT("/api/plugin/token/:id", h.Update)
	r.DELETE("/api/plugin/token/:id", h.Revoke)
	r.GET("/api/plugin/token/:id/logs", h.ListLogs)
	return r
}

func performPluginTokenRequest(r http.Handler, method, target, body, contentType string) *httptest.ResponseRecorder {
	var req *http.Request
	if body != "" {
		req = httptest.NewRequest(method, target, strings.NewReader(body))
	} else {
		req = httptest.NewRequest(method, target, nil)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func newDefaultPluginTokenFixture() *pluginTokenFixture {
	return &pluginTokenFixture{
		tokens: map[int64]*domain.AuthToken{
			7:  {UID: 1, ID: 7, IssueType: 2, Scope: "p:* c:* f:*"},
			8:  {UID: 1, ID: 8, IssueType: 2, Scope: "p:rest,ws c:ObsidianPlugin f:note_r,note_w"},
			9:  {UID: 1, ID: 9, IssueType: 1, Scope: "p:* c:* f:*"},
			10: {UID: 2, ID: 10, IssueType: 2, Scope: "p:* c:* f:*"},
		},
	}
}

func TestPluginTokenManagementBoundaries(t *testing.T) {
	admin := &domain.AuthToken{UID: 1, ID: 7, IssueType: 2, Scope: "p:* c:* f:*"}
	s := &pluginTokenFixture{tokens: map[int64]*domain.AuthToken{
		7: admin, 8: {UID: 1, ID: 8, IssueType: 2}, 9: {UID: 1, ID: 9, IssueType: 1}, 10: {UID: 2, ID: 10, IssueType: 2},
	}}
	a := app.NewTestApp(&app.Services{TokenService: s})
	h := NewPluginTokenHandler(a, nil)
	c, _ := newAdminTestContext("GET", "/api/plugin/tokens", "", 1)
	c.Set("user_token", &pkgapp.UserEntity{UID: 1, TokenID: 7})
	a.Config().User.AdminUID = 0
	_, err := h.authorize(c)
	require.NotNil(t, err)
	a.Config().User.AdminUID = 1
	for _, scope := range []string{"", "p:* c:*", "p:rest c:* f:*", "p:* c:* f:note_r", "p:* c:* f:* f:note_r"} {
		admin.Scope = scope
		_, err := h.authorize(c)
		require.NotNil(t, err, scope)
	}
	admin.Scope = "p:* c:* f:*"
	admin.Vaults = "private"
	_, err = h.authorize(c)
	require.NotNil(t, err)
	admin.Vaults = ""
	admin.IssueType = 1
	_, err = h.authorize(c)
	require.NotNil(t, err)
	admin.IssueType = 2
	for _, id := range []int64{7, 9, 10, 11} {
		_, err := h.authorizeTarget(c, id)
		require.NotNil(t, err, id)
	}
	target, err := h.authorizeTarget(c, 8)
	require.Nil(t, err)
	require.Equal(t, int64(8), target.ID)
}

func TestPluginTokenHandler_List(t *testing.T) {
	t.Run("success merges active and recent clients and never marshals null onlineClients", func(t *testing.T) {
		now := timex.Time(time.Now().Truncate(time.Second))
		s := newDefaultPluginTokenFixture()
		s.listTokens = []*dto.TokenResponse{
			{ID: 7, IssueType: 2, Scope: "p:* c:* f:*", ClientType: "ObsidianPlugin", LastUsedAt: now, ExpiredAt: now, CreatedAt: now},
			{ID: 8, IssueType: 2, Scope: "p:rest,ws c:ObsidianPlugin f:note_r", ClientType: "ObsidianPlugin", LastUsedAt: now, ExpiredAt: now, CreatedAt: now},
			{ID: 9, IssueType: 1, Scope: "p:* c:* f:*", ClientType: "WebGui", LastUsedAt: now, ExpiredAt: now, CreatedAt: now},
		}
		s.recentClients = map[int64][]string{
			7: {"Desktop"},
			8: {"iPhone", "iPhone", ""},
		}

		a := app.NewTestApp(&app.Services{TokenService: s})
		a.Config().User.AdminUID = 1
		wss := pkgapp.NewWebsocketServer(pkgapp.WSConfig{PingWait: 60}, a)
		a.SetWSS(wss)
		attachActivePluginWSClient(t, a, wss, 1, 8, "MacBook")

		h := NewPluginTokenHandler(a, wss)
		r := newPluginTokenRouter(h, 1, 7)

		w := performPluginTokenRequest(r, http.MethodGet, "/api/plugin/tokens", "", "")
		require.Equal(t, http.StatusOK, w.Code)
		assertResponseCode(t, w, code.Success.Code())

		// Verify raw JSON never contains "onlineClients":null
		require.NotContains(t, w.Body.String(), `"onlineClients":null`)
		require.Contains(t, w.Body.String(), `"onlineClients":[]`)

		var resp struct {
			Data dto.PluginTokenListResponse `json:"data"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		require.True(t, resp.Data.CanManage)
		require.Equal(t, int64(7), resp.Data.CurrentTokenID)
		require.Len(t, resp.Data.List, 3)

		// Token 7: current manual token -> not editable/revocable, offline, empty onlineClients
		tok7 := resp.Data.List[0]
		require.Equal(t, int64(7), tok7.ID)
		require.True(t, tok7.IsCurrent)
		require.False(t, tok7.Editable)
		require.False(t, tok7.Revocable)
		require.False(t, tok7.IsWsOnline)
		require.NotNil(t, tok7.OnlineClients)
		require.Empty(t, tok7.OnlineClients)
		require.Equal(t, []string{"Desktop"}, tok7.ActiveClients)

		// Token 8: non-current manual token -> editable/revocable, WS online, merged & deduplicated activeClients
		tok8 := resp.Data.List[1]
		require.Equal(t, int64(8), tok8.ID)
		require.False(t, tok8.IsCurrent)
		require.True(t, tok8.Editable)
		require.True(t, tok8.Revocable)
		require.True(t, tok8.IsWsOnline)
		require.Equal(t, []string{"MacBook"}, tok8.OnlineClients)
		require.Equal(t, []string{"MacBook", "iPhone"}, tok8.ActiveClients)

		// Token 9: login token -> not editable/revocable, offline, empty non-null onlineClients
		tok9 := resp.Data.List[2]
		require.Equal(t, int64(9), tok9.ID)
		require.False(t, tok9.IsCurrent)
		require.False(t, tok9.Editable)
		require.False(t, tok9.Revocable)
		require.False(t, tok9.IsWsOnline)
		require.NotNil(t, tok9.OnlineClients)
		require.Empty(t, tok9.OnlineClients)
	})

	t.Run("rejects unauthorized callers", func(t *testing.T) {
		cases := []struct {
			name     string
			adminUID int
			uid      int64
			tokenID  int64
			mutate   func(s *pluginTokenFixture)
			wantCode int
		}{
			{
				name:     "non-admin user",
				adminUID: 1,
				uid:      2,
				tokenID:  10,
				wantCode: code.ErrorUserIsNotAdmin.Code(),
			},
			{
				name:     "admin uid unset",
				adminUID: 0,
				uid:      1,
				tokenID:  7,
				wantCode: code.ErrorUserIsNotAdmin.Code(),
			},
			{
				name:     "non-manual login token",
				adminUID: 1,
				uid:      1,
				tokenID:  9,
				wantCode: code.ErrorAuthTokenClientRestricted.Code(),
			},
			{
				name:     "vault-restricted token",
				adminUID: 1,
				uid:      1,
				tokenID:  7,
				mutate: func(s *pluginTokenFixture) {
					s.tokens[7].Vaults = "work"
				},
				wantCode: code.ErrorAuthTokenScopeRestricted.Code(),
			},
			{
				name:     "scope-restricted token",
				adminUID: 1,
				uid:      1,
				tokenID:  7,
				mutate: func(s *pluginTokenFixture) {
					s.tokens[7].Scope = "p:rest c:* f:*"
				},
				wantCode: code.ErrorAuthTokenScopeRestricted.Code(),
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				s := newDefaultPluginTokenFixture()
				if tc.mutate != nil {
					tc.mutate(s)
				}
				a := app.NewTestApp(&app.Services{TokenService: s})
				a.Config().User.AdminUID = tc.adminUID
				h := NewPluginTokenHandler(a, nil)
				r := newPluginTokenRouter(h, tc.uid, tc.tokenID)

				w := performPluginTokenRequest(r, http.MethodGet, "/api/plugin/tokens", "", "")
				assertResponseCode(t, w, tc.wantCode)
			})
		}
	})
}

func TestPluginTokenHandler_Update(t *testing.T) {
	t.Run("succeeds with explicit vaults, expiredDays and trimmed structured scope", func(t *testing.T) {
		s := newDefaultPluginTokenFixture()
		a := app.NewTestApp(&app.Services{TokenService: s})
		a.Config().User.AdminUID = 1
		h := NewPluginTokenHandler(a, nil)
		r := newPluginTokenRouter(h, 1, 7)

		body := `{"clientType":"ObsidianPlugin","vaults":"work,personal","expiredDays":90,"protocol":" rest,ws ","client":" ObsidianPlugin ","function":" note_r,note_w "}`
		w := performPluginTokenRequest(r, http.MethodPut, "/api/plugin/token/8", body, "application/json")
		require.Equal(t, http.StatusOK, w.Code)
		assertResponseCode(t, w, code.Success.Code())

		require.Len(t, s.updateCalls, 1)
		call := s.updateCalls[0]
		require.Equal(t, int64(1), call.uid)
		require.Equal(t, int64(8), call.tokenID)
		require.Equal(t, "work,personal", call.params.Vaults)
		require.Equal(t, 90, call.params.ExpiredDays)
		require.Equal(t, "rest,ws", call.params.Protocol)
		require.Equal(t, "ObsidianPlugin", call.params.Client)
		require.Equal(t, "note_r,note_w", call.params.Function)
	})

	t.Run("succeeds with explicit empty vaults when structured scope omitted", func(t *testing.T) {
		s := newDefaultPluginTokenFixture()
		a := app.NewTestApp(&app.Services{TokenService: s})
		a.Config().User.AdminUID = 1
		h := NewPluginTokenHandler(a, nil)
		r := newPluginTokenRouter(h, 1, 7)

		body := `{"vaults":"","expiredDays":30}`
		w := performPluginTokenRequest(r, http.MethodPut, "/api/plugin/token/8", body, "application/json")
		require.Equal(t, http.StatusOK, w.Code)
		assertResponseCode(t, w, code.Success.Code())

		require.Len(t, s.updateCalls, 1)
		require.Equal(t, "", s.updateCalls[0].params.Vaults)
		require.Equal(t, 30, s.updateCalls[0].params.ExpiredDays)
	})

	t.Run("rejects invalid payloads without calling TokenService.Update", func(t *testing.T) {
		cases := []struct {
			name        string
			target      string
			body        string
			contentType string
			wantCode    int
		}{
			{
				name:        "invalid token id",
				target:      "/api/plugin/token/abc",
				body:        `{"vaults":"","expiredDays":30}`,
				contentType: "application/json",
				wantCode:    code.ErrorInvalidParams.Code(),
			},
			{
				name:        "non-positive token id",
				target:      "/api/plugin/token/0",
				body:        `{"vaults":"","expiredDays":30}`,
				contentType: "application/json",
				wantCode:    code.ErrorInvalidParams.Code(),
			},
			{
				name:        "missing vaults field",
				target:      "/api/plugin/token/8",
				body:        `{"expiredDays":30}`,
				contentType: "application/json",
				wantCode:    code.ErrorInvalidParams.Code(),
			},
			{
				name:        "null vaults field",
				target:      "/api/plugin/token/8",
				body:        `{"vaults":null,"expiredDays":30}`,
				contentType: "application/json",
				wantCode:    code.ErrorInvalidParams.Code(),
			},
			{
				name:        "expiredDays below min",
				target:      "/api/plugin/token/8",
				body:        `{"vaults":"","expiredDays":0}`,
				contentType: "application/json",
				wantCode:    code.ErrorInvalidParams.Code(),
			},
			{
				name:        "expiredDays above max",
				target:      "/api/plugin/token/8",
				body:        `{"vaults":"","expiredDays":3651}`,
				contentType: "application/json",
				wantCode:    code.ErrorInvalidParams.Code(),
			},
			{
				name:        "legacy scope field non-empty",
				target:      "/api/plugin/token/8",
				body:        `{"vaults":"","expiredDays":30,"scope":"p:* c:* f:*"}`,
				contentType: "application/json",
				wantCode:    code.ErrorInvalidParams.Code(),
			},
			{
				name:        "legacy scope field empty string",
				target:      "/api/plugin/token/8",
				body:        `{"vaults":"","expiredDays":30,"scope":""}`,
				contentType: "application/json",
				wantCode:    code.ErrorInvalidParams.Code(),
			},
			{
				name:        "legacy scope field uppercase key",
				target:      "/api/plugin/token/8",
				body:        `{"vaults":"","expiredDays":30,"Scope":"rest"}`,
				contentType: "application/json",
				wantCode:    code.ErrorInvalidParams.Code(),
			},
			{
				name:   "null structured permission",
				target: "/api/plugin/token/8", body: `{"vaults":"","expiredDays":30,"function":null}`,
				contentType: "application/json", wantCode: code.ErrorInvalidParams.Code(),
			}, {
				name:   "empty structured permission",
				target: "/api/plugin/token/8", body: `{"vaults":"","expiredDays":30,"client":""}`,
				contentType: "application/json", wantCode: code.ErrorInvalidParams.Code(),
			}, {
				name:        "all whitespace structured scope",
				target:      "/api/plugin/token/8",
				body:        `{"vaults":"","expiredDays":30,"protocol":"   ","client":"  ","function":"\t"}`,
				contentType: "application/json",
				wantCode:    code.ErrorInvalidParams.Code(),
			},
			{
				name:        "single whitespace protocol with empty siblings",
				target:      "/api/plugin/token/8",
				body:        `{"vaults":"","expiredDays":30,"protocol":"   "}`,
				contentType: "application/json",
				wantCode:    code.ErrorInvalidParams.Code(),
			},
			{
				name:        "whitespace-only client with valid siblings",
				target:      "/api/plugin/token/8",
				body:        `{"vaults":"","expiredDays":30,"protocol":"rest","client":"   ","function":"note_r"}`,
				contentType: "application/json",
				wantCode:    code.ErrorInvalidParams.Code(),
			},
			{
				name:        "partial structured scope missing function",
				target:      "/api/plugin/token/8",
				body:        `{"vaults":"","expiredDays":30,"protocol":"rest","client":"ObsidianPlugin"}`,
				contentType: "application/json",
				wantCode:    code.ErrorInvalidParams.Code(),
			},
			{
				name:        "internal whitespace in structured scope",
				target:      "/api/plugin/token/8",
				body:        `{"vaults":"","expiredDays":30,"protocol":"rest c:*","client":"ObsidianPlugin","function":"note_r"}`,
				contentType: "application/json",
				wantCode:    code.ErrorInvalidParams.Code(),
			},
			{
				name:        "non-json content type",
				target:      "/api/plugin/token/8",
				body:        `{"vaults":"","expiredDays":30}`,
				contentType: "text/plain",
				wantCode:    code.ErrorInvalidParams.Code(),
			},
			{
				name:        "self-update rejected",
				target:      "/api/plugin/token/7",
				body:        `{"vaults":"","expiredDays":30}`,
				contentType: "application/json",
				wantCode:    code.ErrorAuthTokenScopeRestricted.Code(),
			},
			{
				name:        "non-manual login target rejected",
				target:      "/api/plugin/token/9",
				body:        `{"vaults":"","expiredDays":30}`,
				contentType: "application/json",
				wantCode:    code.ErrorAuthTokenScopeRestricted.Code(),
			},
			{
				name:        "other user token target rejected",
				target:      "/api/plugin/token/10",
				body:        `{"vaults":"","expiredDays":30}`,
				contentType: "application/json",
				wantCode:    code.ErrorAuthTokenScopeRestricted.Code(),
			},
			{
				name:        "missing target token rejected",
				target:      "/api/plugin/token/999",
				body:        `{"vaults":"","expiredDays":30}`,
				contentType: "application/json",
				wantCode:    code.ErrorInvalidAuthToken.Code(),
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				s := newDefaultPluginTokenFixture()
				a := app.NewTestApp(&app.Services{TokenService: s})
				a.Config().User.AdminUID = 1
				h := NewPluginTokenHandler(a, nil)
				r := newPluginTokenRouter(h, 1, 7)

				w := performPluginTokenRequest(r, http.MethodPut, tc.target, tc.body, tc.contentType)
				assertResponseCode(t, w, tc.wantCode)
				require.Empty(t, s.updateCalls)
			})
		}
	})
}

func TestPluginTokenHandler_Revoke(t *testing.T) {
	t.Run("succeeds for valid manual non-current target", func(t *testing.T) {
		s := newDefaultPluginTokenFixture()
		a := app.NewTestApp(&app.Services{TokenService: s})
		a.Config().User.AdminUID = 1
		h := NewPluginTokenHandler(a, nil)
		r := newPluginTokenRouter(h, 1, 7)

		w := performPluginTokenRequest(r, http.MethodDelete, "/api/plugin/token/8", "", "")
		require.Equal(t, http.StatusOK, w.Code)
		assertResponseCode(t, w, code.Success.Code())
		require.Equal(t, []pluginTokenRevokeCall{{uid: 1, tokenID: 8}}, s.revokeCalls)
	})

	t.Run("rejects self-revoke, login token, invalid id and non-admin", func(t *testing.T) {
		cases := []struct {
			name     string
			uid      int64
			tokenID  int64
			target   string
			wantCode int
		}{
			{
				name:     "self-revoke",
				uid:      1,
				tokenID:  7,
				target:   "/api/plugin/token/7",
				wantCode: code.ErrorAuthTokenScopeRestricted.Code(),
			},
			{
				name:     "login token target",
				uid:      1,
				tokenID:  7,
				target:   "/api/plugin/token/9",
				wantCode: code.ErrorAuthTokenScopeRestricted.Code(),
			},
			{
				name:     "invalid id",
				uid:      1,
				tokenID:  7,
				target:   "/api/plugin/token/0",
				wantCode: code.ErrorInvalidParams.Code(),
			},
			{
				name:     "non-admin caller",
				uid:      2,
				tokenID:  10,
				target:   "/api/plugin/token/8",
				wantCode: code.ErrorUserIsNotAdmin.Code(),
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				s := newDefaultPluginTokenFixture()
				a := app.NewTestApp(&app.Services{TokenService: s})
				a.Config().User.AdminUID = 1
				h := NewPluginTokenHandler(a, nil)
				r := newPluginTokenRouter(h, tc.uid, tc.tokenID)

				w := performPluginTokenRequest(r, http.MethodDelete, tc.target, "", "")
				assertResponseCode(t, w, tc.wantCode)
				require.Empty(t, s.revokeCalls)
			})
		}
	})
}

func TestPluginTokenHandler_ListLogs(t *testing.T) {
	t.Run("returns paginated logs with explicit page and pageSize", func(t *testing.T) {
		now := timex.Time(time.Now().Truncate(time.Second))
		s := newDefaultPluginTokenFixture()
		s.logs = []*dto.TokenLogResponse{
			{ID: 101, Protocol: "ws", Client: "ObsidianPlugin", ClientName: "MacBook", StatusCode: 200, CreatedAt: now},
		}
		s.totalLogs = 42

		a := app.NewTestApp(&app.Services{TokenService: s})
		a.Config().User.AdminUID = 1
		h := NewPluginTokenHandler(a, nil)
		r := newPluginTokenRouter(h, 1, 7)

		w := performPluginTokenRequest(r, http.MethodGet, "/api/plugin/token/8/logs?page=2&pageSize=25", "", "")
		require.Equal(t, http.StatusOK, w.Code)
		assertResponseCode(t, w, code.Success.Code())
		require.Equal(t, []pluginTokenListLogsCall{{uid: 1, tokenID: 8, page: 2, pageSize: 25}}, s.listLogsCalls)

		var resp struct {
			Data struct {
				List  []dto.TokenLogResponse `json:"list"`
				Pager pkgapp.Pager           `json:"pager"`
			} `json:"data"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		require.Len(t, resp.Data.List, 1)
		require.Equal(t, int64(101), resp.Data.List[0].ID)
		require.Equal(t, 42, resp.Data.Pager.TotalRows)
	})

	t.Run("clamps page and pageSize boundaries", func(t *testing.T) {
		cases := []struct {
			name         string
			query        string
			wantPage     int
			wantPageSize int
		}{
			{
				name:         "defaults when omitted",
				query:        "",
				wantPage:     1,
				wantPageSize: 10,
			},
			{
				name:         "clamps zero values",
				query:        "?page=0&pageSize=0",
				wantPage:     1,
				wantPageSize: 10,
			},
			{
				name:         "clamps negative values",
				query:        "?page=-4&pageSize=-20",
				wantPage:     1,
				wantPageSize: 10,
			},
			{
				name:         "clamps oversized pageSize to 100",
				query:        "?page=3&pageSize=500",
				wantPage:     3,
				wantPageSize: 100,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				s := newDefaultPluginTokenFixture()
				a := app.NewTestApp(&app.Services{TokenService: s})
				a.Config().User.AdminUID = 1
				h := NewPluginTokenHandler(a, nil)
				r := newPluginTokenRouter(h, 1, 7)

				w := performPluginTokenRequest(r, http.MethodGet, "/api/plugin/token/8/logs"+tc.query, "", "")
				require.Equal(t, http.StatusOK, w.Code)
				assertResponseCode(t, w, code.Success.Code())
				require.Equal(t, []pluginTokenListLogsCall{{
					uid:      1,
					tokenID:  8,
					page:     tc.wantPage,
					pageSize: tc.wantPageSize,
				}}, s.listLogsCalls)
			})
		}
	})

	t.Run("rejects invalid id and unauthorized callers", func(t *testing.T) {
		s := newDefaultPluginTokenFixture()
		a := app.NewTestApp(&app.Services{TokenService: s})
		a.Config().User.AdminUID = 1
		h := NewPluginTokenHandler(a, nil)

		rAdmin := newPluginTokenRouter(h, 1, 7)
		w := performPluginTokenRequest(rAdmin, http.MethodGet, "/api/plugin/token/invalid/logs", "", "")
		assertResponseCode(t, w, code.ErrorInvalidParams.Code())
		require.Empty(t, s.listLogsCalls)

		rNonAdmin := newPluginTokenRouter(h, 2, 10)
		w = performPluginTokenRequest(rNonAdmin, http.MethodGet, "/api/plugin/token/8/logs", "", "")
		assertResponseCode(t, w, code.ErrorUserIsNotAdmin.Code())
		require.Empty(t, s.listLogsCalls)
	})
}
