package routers

import (
	"embed"
	"net"
	"net/http"
	"path/filepath"
	"time"

	"github.com/haierkeys/fast-note-sync-service/internal/app"
	"github.com/haierkeys/fast-note-sync-service/internal/middleware"
	pkgapp "github.com/haierkeys/fast-note-sync-service/pkg/app"
	"github.com/haierkeys/fast-note-sync-service/pkg/limiter"
	"github.com/haierkeys/fast-note-sync-service/pkg/util"

	"github.com/gin-gonic/gin"
	ut "github.com/go-playground/universal-translator"
	"github.com/lxzan/gws"
	"go.uber.org/zap"
)

var methodLimiters = limiter.NewMethodLimiter().AddBuckets(
	limiter.BucketRule{
		Key:          "/auth",
		FillInterval: time.Second,
		Capacity:     10,
		Quantum:      10,
	},
	limiter.BucketRule{
		Key:          "/api/user/login",
		PerClient:    true,
		FillInterval: time.Second,
		Capacity:     5,
		Quantum:      1,
	},
	limiter.BucketRule{
		Key:          "/api/share/verify",
		FillInterval: time.Second,
		Capacity:     10,
		Quantum:      1,
	},
	limiter.BucketRule{
		Key:          "/api/share/note",
		FillInterval: time.Second,
		Capacity:     10,
		Quantum:      1,
	},
)

// globalLimiters 全局兜底桶：不区分客户端，限制登录接口失败总速率（每秒 50 次），
// 防止大量来源地址各自不超单客户端限额时的分布式撞库。在 methodLimiters 之后检查，
// 已被单客户端桶拒绝的请求不消耗全局额度；只有失败登录消耗额度（见 middleware.FailureRateLimiter）。
var globalLimiters = limiter.NewMethodLimiter().AddBuckets(
	limiter.BucketRule{
		Key:          "/api/user/login",
		FillInterval: time.Second,
		Capacity:     50,
		Quantum:      50,
	},
)

func NewRouter(frontendFiles embed.FS, appContainer *app.App, uni *ut.UniversalTranslator) *gin.Engine {

	// Get configuration
	// 获取配置
	cfg := appContainer.Config()

	// Convert custom response headers to http.Header for WebSocket handshake
	// 将自定义响应头转换为 http.Header 以便 WebSocket 握手使用
	var responseHeader = make(http.Header)
	for k, v := range cfg.Server.CustomResponseHeaders {
		responseHeader.Set(k, v)
	}

	var wss = pkgapp.NewWebsocketServer(pkgapp.WSConfig{
		GWSOption: gws.ServerOption{
			ResponseHeader:   responseHeader,
			CheckUtf8Enabled: *cfg.App.WebSocketCheckUtf8Enabled,
			ParallelEnabled:  *cfg.App.WebSocketParallelEnabled, // Enable parallel message processing from config
			// 从配置开启并行消息处理
			Recovery: gws.Recovery, // Enable exception recovery
			// 开启异常恢复
			PermessageDeflate: gws.PermessageDeflate{
				Enabled:               *cfg.App.WebSocketCompressionEnabled,
				Level:                 cfg.App.WebSocketCompressionLevel,
				Threshold:             cfg.App.WebSocketCompressionThreshold,
				ServerContextTakeover: true,
				ClientContextTakeover: true,
			}, // Enable compression from config
			// 从配置开启压缩
			ParallelGolimit:    cfg.App.WebSocketParallelGolimit,
			ReadMaxPayloadSize: int(util.ParseSize(cfg.App.WebSocketReadMaxPayloadSize, 1024*1024*64)), // Load from config, default 64MB
			// 从配置读取，默认 64MB
			WriteMaxPayloadSize: int(util.ParseSize(cfg.App.WebSocketWriteMaxPayloadSize, 1024*1024*64)), // Load from config, default 64MB
			// 从配置读取，默认 64MB
		},
		// WriteTimeout application-layer write deadline for outbound messages, from config
		// (already resolved: nil-vs-explicit-0 distinguished by defaults.Set on the *int field)
		// WriteTimeout 应用层出站消息写超时，来自配置（已解析：*int 字段上 defaults.Set 已区分 nil 与显式 0）
		WriteTimeout: time.Duration(*cfg.App.WebSocketWriteTimeout) * time.Second,
		JournalDir: func() string {
			dbPath := cfg.Database.Path
			if dbPath == "" {
				dbPath = filepath.Join("storage", "database", "db.sqlite3")
			}
			return filepath.Join(filepath.Dir(dbPath), "sync_journal")
		}(),
	}, appContainer)
	appContainer.SetWSS(wss)

	// Initialize WebSocket routes
	// 初始化 WebSocket 路由
	initWebSocketRoutes(wss, appContainer)

	r := newRouterEngine(cfg.Server.TrustedProxies, appContainer.Logger())
	r.Use(middleware.Proxy(cfg.Server.TrustedProxies))
	r.Use(middleware.Cors(cfg.Server.CORSAllowedOrigins, cfg.Server.ExtApiUrl))
	if len(cfg.Server.CustomResponseHeaders) > 0 {
		r.Use(middleware.CustomHeaders(cfg.Server.CustomResponseHeaders))
	}

	// Register Static routes
	// 注册静态资源路由
	// If independent ports are configured, the main port only provides necessary static files (for API/compatibility)
	// 如果配置了独立端口，则主端口仅提供必要的静态资源，不再提供 Web/Share 页面访问
	registerStaticFiles(r, frontendFiles, appContainer)
	if cfg.Server.WebGuiPort == "" {
		registerWebGuiRoutes(r, frontendFiles, appContainer)
	}
	registerOAuthAuthorizePageRoutes(r, frontendFiles, appContainer)
	if cfg.Server.SharePort == "" {
		registerShareRoutes(r, frontendFiles, appContainer)
	}
	registerOAuthMetadataRoutes(r, appContainer)

	// Register API routes
	// 注册 API 路由
	registerAPIRoutes(r, appContainer, wss, uni)

	// Register OpenAPI/Swagger routes only for non ReleaseMode
	// 注册 OpenAPI/Swagger 路由
	if gin.Mode() != gin.ReleaseMode {
		registerOpenAPIRoutes(r, frontendFiles)
	}

	r.NoRoute(middleware.NoFound())

	return r
}

func NewWebGuiRouter(frontendFiles embed.FS, appContainer *app.App) *gin.Engine {
	cfg := appContainer.Config()
	r := newRouterEngine(cfg.Server.TrustedProxies, appContainer.Logger())
	r.Use(middleware.Proxy(cfg.Server.TrustedProxies))
	r.Use(middleware.Cors(cfg.Server.CORSAllowedOrigins, cfg.Server.ExtApiUrl))
	if len(cfg.Server.CustomResponseHeaders) > 0 {
		r.Use(middleware.CustomHeaders(cfg.Server.CustomResponseHeaders))
	}

	registerStaticFiles(r, frontendFiles, appContainer)
	registerWebGuiRoutes(r, frontendFiles, appContainer)
	registerOAuthAuthorizePageRoutes(r, frontendFiles, appContainer)

	r.NoRoute(middleware.NoFound())
	return r
}

func NewShareRouter(frontendFiles embed.FS, appContainer *app.App) *gin.Engine {
	cfg := appContainer.Config()
	r := newRouterEngine(cfg.Server.TrustedProxies, appContainer.Logger())
	r.Use(middleware.Proxy(cfg.Server.TrustedProxies))
	r.Use(middleware.Cors(cfg.Server.CORSAllowedOrigins, cfg.Server.ExtApiUrl))
	if len(cfg.Server.CustomResponseHeaders) > 0 {
		r.Use(middleware.CustomHeaders(cfg.Server.CustomResponseHeaders))
	}

	registerStaticFiles(r, frontendFiles, appContainer)
	registerShareRoutes(r, frontendFiles, appContainer)

	r.NoRoute(middleware.NoFound())
	return r
}

// newRouterEngine trusts forwarding headers only from the configured reverse proxies.
// Invalid entries (neither IP nor CIDR) are skipped with a warning instead of aborting startup.
// newRouterEngine 只信任配置的反向代理转发头；非法项（非 IP/CIDR）跳过并打 warn 日志，不中止启动。
func newRouterEngine(trustedProxies []string, logger *zap.Logger) *gin.Engine {
	if len(trustedProxies) == 0 {
		trustedProxies = []string{"127.0.0.1", "::1"}
	}
	valid := make([]string, 0, len(trustedProxies))
	for _, proxy := range trustedProxies {
		if net.ParseIP(proxy) == nil {
			if _, _, err := net.ParseCIDR(proxy); err != nil {
				logger.Warn("server.trusted-proxies: invalid entry ignored (expect IP or CIDR)", zap.String("entry", proxy))
				continue
			}
		}
		valid = append(valid, proxy)
	}
	r := gin.New()
	if err := r.SetTrustedProxies(valid); err != nil {
		panic(err)
	}
	return r
}
