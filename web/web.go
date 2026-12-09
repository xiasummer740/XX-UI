// Package web provides the main web server implementation for the XX-UI panel,
// including HTTP/HTTPS serving, routing, templates, and background job scheduling.
package web

import (
	"context"
	"crypto/tls"
	"embed"
	"html/template"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/XiaSummer740/XX-UI/config"
	"github.com/XiaSummer740/XX-UI/logger"
	"github.com/XiaSummer740/XX-UI/util/common"
	"github.com/XiaSummer740/XX-UI/util/random"
	"github.com/XiaSummer740/XX-UI/web/controller"
	"github.com/XiaSummer740/XX-UI/web/job"
	"github.com/XiaSummer740/XX-UI/web/locale"
	"github.com/XiaSummer740/XX-UI/web/middleware"
	"github.com/XiaSummer740/XX-UI/web/network"
	"github.com/XiaSummer740/XX-UI/web/service"
	"github.com/XiaSummer740/XX-UI/web/websocket"

	"github.com/gin-contrib/gzip"
	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/robfig/cron/v3"
)

//go:embed assets
var assetsFS embed.FS

//go:embed html/*
var htmlFS embed.FS

//go:embed translation/*
var i18nFS embed.FS

var startTime = time.Now()

type wrapAssetsFS struct {
	embed.FS
}

func (f *wrapAssetsFS) Open(name string) (fs.File, error) {
	file, err := f.FS.Open("assets/" + name)
	if err != nil {
		return nil, err
	}
	return &wrapAssetsFile{
		File: file,
	}, nil
}

type wrapAssetsFile struct {
	fs.File
}

func (f *wrapAssetsFile) Stat() (fs.FileInfo, error) {
	info, err := f.File.Stat()
	if err != nil {
		return nil, err
	}
	return &wrapAssetsFileInfo{
		FileInfo: info,
	}, nil
}

type wrapAssetsFileInfo struct {
	fs.FileInfo
}

func (f *wrapAssetsFileInfo) ModTime() time.Time {
	return startTime
}

// EmbeddedHTML returns the embedded HTML templates filesystem for reuse by other servers.
func EmbeddedHTML() embed.FS {
	return htmlFS
}

// EmbeddedAssets returns the embedded assets filesystem for reuse by other servers.
func EmbeddedAssets() embed.FS {
	return assetsFS
}

// Server represents the main web server for the XX-UI panel with controllers, services, and scheduled jobs.
type Server struct {
	httpServer *http.Server
	listener   net.Listener

	index *controller.IndexController
	panel *controller.XUIController
	api   *controller.APIController
	ws    *controller.WebSocketController

	xrayService      service.XrayService
	settingService   service.SettingService
	tgbotService     service.Tgbot
	customGeoService *service.CustomGeoService

	wsHub *websocket.Hub

	cron *cron.Cron

	ctx    context.Context
	cancel context.CancelFunc
}

// NewServer creates a new web server instance with a cancellable context.
func NewServer() *Server {
	ctx, cancel := context.WithCancel(context.Background())
	return &Server{
		ctx:    ctx,
		cancel: cancel,
	}
}

// getHtmlFiles walks the local `web/html` directory and returns a list of
// template file paths. Used only in debug/development mode.
func (s *Server) getHtmlFiles() ([]string, error) {
	files := make([]string, 0)
	dir, _ := os.Getwd()
	err := fs.WalkDir(os.DirFS(dir), "web/html", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		files = append(files, path)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return files, nil
}

// getHtmlTemplate parses embedded HTML templates from the bundled `htmlFS`
// using the provided template function map and returns the resulting
// template set for production usage.
func (s *Server) getHtmlTemplate(funcMap template.FuncMap) (*template.Template, error) {
	t := template.New("").Funcs(funcMap)
	err := fs.WalkDir(htmlFS, "html", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		if d.IsDir() {
			newT, err := t.ParseFS(htmlFS, path+"/*.html")
			if err != nil {
				// ignore
				return nil
			}
			t = newT
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return t, nil
}

// initRouter initializes Gin, registers middleware, templates, static
// assets, controllers and returns the configured engine.
func (s *Server) initRouter() (*gin.Engine, error) {
	if config.IsDebug() {
		gin.SetMode(gin.DebugMode)
	} else {
		gin.DefaultWriter = io.Discard
		gin.DefaultErrorWriter = io.Discard
		gin.SetMode(gin.ReleaseMode)
	}

	engine := gin.Default()
	// Gin trusts every proxy by default, which means any client can pick its own
	// X-Forwarded-For value and therefore its own rate-limit bucket. The service
	// only needs the direct peer address: the forwarded headers are read (and
	// validated) explicitly where they are actually wanted.
	if err := engine.SetTrustedProxies(nil); err != nil {
		return nil, err
	}

	// Session-authenticated routes get rate-limited in api.go
	// Remote API routes (API key auth) are excluded from rate limiting

	webDomain, err := s.settingService.GetWebDomain()
	if err != nil {
		return nil, err
	}

	if webDomain != "" {
		engine.Use(middleware.DomainValidatorMiddleware(webDomain))
	}

	secret, err := s.settingService.GetSecret()
	if err != nil {
		return nil, err
	}

	basePath, err := s.settingService.GetBasePath()
	if err != nil {
		return nil, err
	}
	engine.Use(gzip.Gzip(gzip.BestSpeed)) // 1 核机器：JSON 压缩用最快档，省 CPU 换一点带宽
	assetsBasePath := basePath + "assets/"

	store := cookie.NewStore(secret)
	// Configure default session cookie options, including expiration (MaxAge)
	sessionOptions := sessions.Options{
		Path:     basePath,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	}
	if sessionMaxAge, err := s.settingService.GetSessionMaxAge(); err == nil && sessionMaxAge > 0 {
		sessionOptions.MaxAge = sessionMaxAge * 60 // minutes -> seconds
	}
	store.Options(sessionOptions)
	engine.Use(sessions.Sessions("XX-UI", store))
	engine.Use(func(c *gin.Context) {
		c.Set("base_path", basePath)
	})
	engine.Use(func(c *gin.Context) {
		uri := c.Request.RequestURI
		if strings.HasPrefix(uri, assetsBasePath) {
			// 静态资源（js/css/图片）可以长时间缓存
			c.Header("Cache-Control", "max-age=31536000")
			return
		}
		// 页面和接口一律不缓存：面板升级后用户刷新就能看到新界面，
		// 不会出现「功能明明上线了但页面还是旧的」。
		c.Header("Cache-Control", "no-store, no-cache, must-revalidate")
		c.Header("Pragma", "no-cache")
		c.Header("Expires", "0")
	})

	// init i18n
	err = locale.InitLocalizer(i18nFS, &s.settingService)
	if err != nil {
		return nil, err
	}

	// Apply locale middleware for i18n
	i18nWebFunc := func(key string, params ...string) string {
		return locale.I18n(locale.Web, key, params...)
	}
	// Register template functions before loading templates
	funcMap := template.FuncMap{
		"i18n": i18nWebFunc,
	}
	engine.SetFuncMap(funcMap)
	engine.Use(locale.LocalizerMiddleware())

	// set static files and template
	if config.IsDebug() {
		// for development
		files, err := s.getHtmlFiles()
		if err != nil {
			return nil, err
		}
		// Use the registered func map with the loaded templates
		engine.LoadHTMLFiles(files...)
		engine.StaticFS(basePath+"assets", http.FS(os.DirFS("web/assets")))
	} else {
		// for production
		template, err := s.getHtmlTemplate(funcMap)
		if err != nil {
			return nil, err
		}
		engine.SetHTMLTemplate(template)
		engine.StaticFS(basePath+"assets", http.FS(&wrapAssetsFS{FS: assetsFS}))
	}

	// Apply the redirect middleware (`/xui` to `/panel`)
	engine.Use(middleware.RedirectMiddleware(basePath))

	g := engine.Group(basePath)

	s.index = controller.NewIndexController(g)
	s.panel = controller.NewXUIController(g)
	s.api = controller.NewAPIController(g, s.customGeoService)

	// Initialize WebSocket hub
	s.wsHub = websocket.NewHub()
	go s.wsHub.Run()

	// Initialize WebSocket controller
	s.ws = controller.NewWebSocketController(s.wsHub)
	// Register WebSocket route with basePath (g already has basePath prefix)
	g.GET("/ws", s.ws.HandleWebSocket)

	// Chrome DevTools endpoint for debugging web apps
	engine.GET("/.well-known/appspecific/com.chrome.devtools.json", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{})
	})

	// Add a catch-all route to handle undefined paths and return 404
	engine.NoRoute(func(c *gin.Context) {
		c.AbortWithStatus(http.StatusNotFound)
	})

	return engine, nil
}

// startTask schedules background jobs (Xray checks, traffic jobs, cron
// jobs) which the panel relies on for periodic maintenance and monitoring.
func (s *Server) startTask() {
	s.customGeoService.EnsureOnStartup()
	err := s.xrayService.RestartXray(true)
	if err != nil {
		logger.Warning("start xray failed:", err)
	}
	// Check whether xray is running every second
	s.cron.AddJob("@every 1s", job.NewCheckXrayRunningJob())

	// Check if xray needs to be restarted every 30 seconds
	s.cron.AddFunc("@every 30s", func() {
		if s.xrayService.IsNeedRestartAndSetFalse() {
			// 必须 isForce=true。原因：IsNeedRestartAndSetFalse() 已经把
			// isNeedXrayRestart 置为 false 了，而 RestartXray(false) 内部有短路：
			//   if !isForce && p.GetConfig().Equals(xrayConfig) && !isNeedXrayRestart.Load() { return nil }
			// 标记已被清 → !Load() 恒为 true，只要内存配置和磁盘配置恰好相等
			// 就直接 return nil：不重启、不报错，标记也没了。结果是新加的入站
			// 永远加载不进来，端口一直不监听，而面板上一切看着正常。
			// 2026-11-07 入站 21（2087）就是这么变成"不可用"的。
			if err := s.xrayService.RestartXray(true); err != nil {
				logger.Error("restart xray failed:", err)
				// 失败要把标记放回去，否则这一轮消费完就再没机会 ——
				// 只能等用户手动点重启，或者等 6 小时那个定时任务兜底。
				s.xrayService.SetToNeedRestart()
			}
		}
	})

	go func() {
		time.Sleep(time.Second * 5)
		// Statistics every 10 seconds, start the delay for 5 seconds for the first time, and staggered with the time to restart xray
		s.cron.AddJob("@every 10s", job.NewXrayTrafficJob())
	}()

	// check client ips from log file every 10 sec
	s.cron.AddJob("@every 10s", job.NewCheckClientIpJob())

	// check client ips from log file every day
	s.cron.AddJob("@daily", job.NewClearLogsJob())

	// Inbound traffic reset jobs
	// The job computes "today" itself, so it must use the same time zone as the
	// scheduler; otherwise a panel configured for a different zone than the host
	// shifts every reset boundary by a day.
	resetLoc, _ := s.settingService.GetTimeLocation()
	// Run every hour
	s.cron.AddJob("@hourly", job.NewPeriodicTrafficResetJob("hourly").WithLocation(resetLoc))
	// Run once a day, midnight
	s.cron.AddJob("@daily", job.NewPeriodicTrafficResetJob("daily").WithLocation(resetLoc))
	// Run once a week, midnight between Sat/Sun
	s.cron.AddJob("@weekly", job.NewPeriodicTrafficResetJob("weekly").WithLocation(resetLoc))
	// Run once a month, midnight, first of month
	s.cron.AddJob("@monthly", job.NewPeriodicTrafficResetJob("monthly").WithLocation(resetLoc))
	// Run once a day for custom_date inbounds (check if today matches resetDay)
	s.cron.AddJob("@daily", job.NewPeriodicTrafficResetJob("custom_date").WithLocation(resetLoc))

	// Database auto backup scheduling - runs daily at midnight
	s.cron.AddJob("@daily", job.NewDbBackupJob())

	// Traffic history snapshots grow with every reset cycle; prune old rows daily.
	s.cron.AddJob("@daily", job.NewTrafficHistoryCleanupJob())

	// VPS 套餐流量阈值提醒：每小时检查一次，越过 80%/95% 发 Telegram。
	s.cron.AddJob("@hourly", job.NewVPSQuotaJob())
	// 整机网卡流量采样：每分钟一次，差分累加到当前计费周期（厂商同口径）
	s.cron.AddJob("@every 1m", job.NewVPSNetSampleJob())
	// IP/TCP 封锁监测：每 20 秒做一次超时判定，并把状态跃迁推 Telegram。
	// 探针本身每 30 秒从家宽侧上报一次，这里只负责「没上报」和「出事了」这两件事。
	s.cron.AddJob("@every 20s", job.NewVPSProbeWatchJob())

	// 节点在线监控：每 5 分钟真实握手一次，连续失败/恢复时发 Telegram。
	s.cron.AddJob("@every 5m", job.NewNodeMonitorJob())
	// 每天自动体检（异常推 TG）
	s.cron.AddJob("@daily", job.NewHealthCheckJob())
	// 订阅守卫拉黑事件汇总推送
	s.cron.AddJob("@every 1m", job.NewSubGuardNotifyJob())

	// 流量商店：买家点了「我已付款」但迟迟没人确认时，再提醒一次管理员
	s.cron.AddJob("@every 5m", job.NewShopPendingJob())

	// 流量商店：每 20 秒主动查单，回调丢了也能自动开通
	s.cron.AddJob("@every 20s", job.NewShopReconcileJob())

	// 流量商店：每 30 分钟检查用量/到期，提醒买家续费
	s.cron.AddJob("@every 30m", job.NewShopUsageJob())

	// 三网延迟监测：每分钟检查一次是否到点（实际间隔由设置决定，默认 5 分钟）
	s.cron.AddJob("@every 1s", job.NewLatencyMonitorJob())
	// 服务器状态卡片已下线，先停采集（模块恢复时把这行改回来）
	// s.cron.AddJob("@every 1s", job.NewSysmonJob())

	// 每天 03:00 把数据库备份发到邮箱（整机挂掉也不丢数据）
	// 注意：这里的 cron 实例是 WithSeconds()，表达式必须是 6 段（秒 分 时 日 月 周）。
	// 之前写的 "0 3 * * *" 只有 5 段，AddJob 直接报错被吞掉，任务根本没注册上，
	// 表现就是「开关开着却一直收不到邮件」。
	backupCron := os.Getenv("XUI_BACKUP_CRON")
	if backupCron == "" {
		backupCron = "0 0 3 * * *"
	}
	if _, err := s.cron.AddJob(normalizeCronSpec(backupCron), job.NewDbEmailBackupJob()); err != nil {
		logger.Error("注册每日邮箱备份任务失败: ", err)
	} else {
		logger.Info("每日邮箱备份任务已注册: ", normalizeCronSpec(backupCron))
	}

	// Xray periodic restart scheduling
	if xrayRestartEnabled, _ := s.settingService.GetXrayRestartEnabled(); xrayRestartEnabled {
		xrayRestartCron, err := s.settingService.GetXrayRestartCron()
		if err != nil || xrayRestartCron == "" {
			xrayRestartCron = "@every 6h"
		}
		s.cron.AddFunc(xrayRestartCron, func() {
			logger.Info("Periodic xray restart triggered by cron schedule")
			err := s.xrayService.RestartXray(true)
			if err != nil {
				logger.Warning("Periodic xray restart failed:", err)
			} else {
				logger.Info("Periodic xray restart completed successfully")
			}
		})
		logger.Infof("Xray periodic restart enabled, running at: %s", xrayRestartCron)
	}

	// LDAP sync scheduling
	if ldapEnabled, _ := s.settingService.GetLdapEnable(); ldapEnabled {
		runtime, err := s.settingService.GetLdapSyncCron()
		if err != nil || runtime == "" {
			runtime = "@every 1m"
		}
		j := job.NewLdapSyncJob()
		// job has zero-value services with method receivers that read settings on demand
		s.cron.AddJob(runtime, j)
	}

	// Make a traffic condition every day, 8:30
	isTgbotenabled, err := s.settingService.GetTgbotEnabled()
	if (err == nil) && (isTgbotenabled) {
		runtime, err := s.settingService.GetTgbotRuntime()
		if err != nil || runtime == "" {
			logger.Errorf("Add NewStatsNotifyJob error[%s], Runtime[%s] invalid, will run default", err, runtime)
			runtime = "@daily"
		}
		logger.Infof("Tg notify enabled,run at %s", runtime)
		_, err = s.cron.AddJob(runtime, job.NewStatsNotifyJob())
		if err != nil {
			logger.Warning("Add NewStatsNotifyJob error", err)
			return
		}

		// check for Telegram bot callback query hash storage reset
		s.cron.AddJob("@every 2m", job.NewCheckHashStorageJob())

		// Check CPU load and alarm to TgBot if threshold passes
		cpuThreshold, err := s.settingService.GetTgCpu()
		if (err == nil) && (cpuThreshold > 0) {
			s.cron.AddJob("@every 10s", job.NewCheckCpuJob())
		}
	}
}

// Start initializes and starts the web server with configured settings, routes, and background jobs.
func (s *Server) Start() (err error) {
	// This is an anonymous function, no function name
	defer func() {
		if err != nil {
			s.Stop()
		}
	}()

	loc, err := s.settingService.GetTimeLocation()
	if err != nil {
		return err
	}
	// Recover keeps a panic inside a job from taking the whole panel down, and
	// SkipIfStillRunning prevents a slow run (traffic/DB contention) from being
	// overlapped by the next tick, which would corrupt the read-modify-write
	// traffic accounting.
	cronLogger := logger.CronLogger{}
	s.cron = cron.New(
		cron.WithLocation(loc),
		cron.WithSeconds(),
		cron.WithChain(cron.Recover(cronLogger), cron.SkipIfStillRunning(cronLogger)),
	)
	s.cron.Start()

	s.customGeoService = service.NewCustomGeoService()

	// Panel URI path randomization
	uriRandomize, _ := s.settingService.GetUriRandomizeEnable()
	if uriRandomize {
		currentBasePath, _ := s.settingService.GetBasePath()
		// Generate random base path (e.g., /a7x3k9m2/)
		randomPath := "/" + random.Seq(8) + "/"
		if currentBasePath != randomPath {
			err := s.settingService.SetBasePath(randomPath)
			if err != nil {
				logger.Warning("Failed to set randomized base path:", err)
			} else {
				logger.Infof("Panel URI randomized to: %s", randomPath)
			}
		}
	}

	engine, err := s.initRouter()
	if err != nil {
		return err
	}

	certFile, err := s.settingService.GetCertFile()
	if err != nil {
		return err
	}
	keyFile, err := s.settingService.GetKeyFile()
	if err != nil {
		return err
	}
	listen, err := s.settingService.GetListen()
	if err != nil {
		return err
	}
	port, err := s.settingService.GetPort()
	if err != nil {
		return err
	}
	// Security: If no certificate is configured, force listen address to localhost
	// to prevent the panel from being exposed on the public network without encryption.
	if certFile == "" || keyFile == "" {
		logger.Info("No certificate configured. Forcing listen address to localhost for security.")
		logger.Info("Access is only possible via SSH tunnel (e.g., http://127.0.0.1).")
		listen = fallbackToLocalhost(listen)
	}
	listenAddr := net.JoinHostPort(listen, strconv.Itoa(port))

	baseListener, err := net.Listen("tcp", listenAddr)
	if err != nil {
		return err
	}

	// Wrap listener with TCP Keep-Alive support (5 second period)
	tcpListener, ok := baseListener.(*net.TCPListener)
	var listener net.Listener
	if !ok {
		logger.Warning("Listener is not a TCPListener, cannot set Keep-Alive.")
		listener = baseListener
	} else {
		kaListener := &keepAliveListener{
			TCPListener:     tcpListener,
			KeepAlivePeriod: 5 * time.Second,
		}
		listener = net.Listener(kaListener)
	}

	if certFile != "" && keyFile != "" {
		cert, err := tls.LoadX509KeyPair(certFile, keyFile)
		if err == nil {
			c := &tls.Config{
				Certificates: []tls.Certificate{cert},
			}
			listener = network.NewAutoHttpsListener(listener)
			listener = tls.NewListener(listener, c)
			logger.Info("Web server running HTTPS on", listener.Addr())
		} else {
			logger.Error("Error loading certificates:", err)
			logger.Info("Web server running HTTP on", listener.Addr())
		}
	} else {
		logger.Info("Web server running HTTP on", listener.Addr())
	}
	s.listener = listener

	s.httpServer = &http.Server{
		Handler:      engine,
		ReadTimeout:  120 * time.Second,
		WriteTimeout: 120 * time.Second,
	}

	go func() {
		s.httpServer.Serve(listener)
	}()

	// 流量商店：在标准端口开一个纯 HTTP 回调入口（BufPay 这类平台只肯往 80/443 发）
	s.startShopNotifyProxy()

	s.startTask()

	isTgbotenabled, err := s.settingService.GetTgbotEnabled()
	if (err == nil) && (isTgbotenabled) {
		tgBot := s.tgbotService.NewTgbot()
		tgBot.Start(i18nFS)
	}

	return nil
}

// Stop gracefully shuts down the web server, stops Xray, cron jobs, and Telegram bot.
func (s *Server) Stop() error {
	var err1 error
	if s.httpServer != nil {
		err1 = s.httpServer.Shutdown(context.Background())
	}
	s.cancel()
	s.xrayService.StopXray()
	if s.cron != nil {
		s.cron.Stop()
	}
	if s.tgbotService.IsRunning() {
		s.tgbotService.Stop()
	}
	// Gracefully stop WebSocket hub
	if s.wsHub != nil {
		s.wsHub.Stop()
	}
	var err2 error
	if s.listener != nil {
		err2 = s.listener.Close()
	}
	return common.Combine(err1, err2)
}

// GetCtx returns the server's context for cancellation and deadline management.
func (s *Server) GetCtx() context.Context {
	return s.ctx
}

// GetCron returns the server's cron scheduler instance.
// normalizeCronSpec 把 5 段 cron 补成 6 段（本实例 cron.WithSeconds()），
// 否则 5 段表达式会被判为非法，任务静默不执行。
func normalizeCronSpec(spec string) string {
	fields := strings.Fields(strings.TrimSpace(spec))
	if len(fields) == 5 {
		return "0 " + strings.Join(fields, " ")
	}
	return spec
}

func (s *Server) GetCron() *cron.Cron {
	return s.cron
}

// GetWSHub returns the WebSocket hub instance.
func (s *Server) GetWSHub() any {
	return s.wsHub
}

func (s *Server) RestartXray() error {
	return s.xrayService.RestartXray(true)
}

// keepAliveListener wraps a TCPListener to set TCP Keep-Alive on accepted connections.
type keepAliveListener struct {
	*net.TCPListener
	KeepAlivePeriod time.Duration
}

func (l *keepAliveListener) Accept() (net.Conn, error) {
	tc, err := l.TCPListener.AcceptTCP()
	if err != nil {
		return nil, err
	}
	tc.SetKeepAlive(true)
	tc.SetKeepAlivePeriod(l.KeepAlivePeriod)
	return tc, nil
}

// fallbackToLocalhost forces the listen address to localhost when no certificate is configured.
// This prevents the panel from being exposed on the public network without encryption.
func fallbackToLocalhost(listen string) string {
	if listen == "0.0.0.0" || listen == "" || strings.HasPrefix(listen, "0.0.0.0:") {
		return "127.0.0.1"
	}
	// If it's an IPv6 all-interfaces address
	if listen == "::" || listen == "[::]" {
		return "127.0.0.1"
	}
	return listen
}
