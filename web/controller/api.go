package controller

import (
	"net/http"
	"time"

	"github.com/XiaSummer740/XX-UI/logger"
	"github.com/XiaSummer740/XX-UI/web/middleware"
	"github.com/XiaSummer740/XX-UI/web/service"
	"github.com/XiaSummer740/XX-UI/web/session"

	"github.com/gin-gonic/gin"
)

// APIController handles the main API routes for the XX-UI panel, including inbounds and server management.
type APIController struct {
	BaseController
	inboundController *InboundController
	serverController  *ServerController
	shopController    *ShopController
	Tgbot             service.Tgbot
}

// NewAPIController creates a new APIController instance and initializes its routes.
func NewAPIController(g *gin.RouterGroup, customGeo *service.CustomGeoService) *APIController {
	a := &APIController{}
	a.initRouter(g, customGeo)
	return a
}

// checkAPIAuth is a middleware that returns 404 for unauthenticated API requests
// to hide the existence of API endpoints from unauthorized users
func (a *APIController) checkAPIAuth(c *gin.Context) {
	// Log the path only: the query string is fully attacker controlled.
	if !session.IsLogin(c) {
		logger.Warning("[checkAPIAuth] Session not logged in, returning 404 for: " + c.Request.Method + " " + c.Request.URL.Path)
		c.AbortWithStatus(http.StatusNotFound)
		return
	}
	logger.Debug("[checkAPIAuth] Session valid for: " + c.Request.Method + " " + c.Request.URL.Path)
	c.Next()
}

// initRouter sets up the API routes for inbounds, server, and other endpoints.
func (a *APIController) initRouter(g *gin.RouterGroup, customGeo *service.CustomGeoService) {
	// Main API group (session auth + rate limited)
	api := g.Group("/panel/api")
	api.Use(middleware.SameOrigin())
	api.Use(a.checkAPIAuth)
	// 面板是单用户已登录界面，1200 次/分钟足够宽松；
	// 之前的 500 次/分钟在页面开着几小时后会被限流打到 429。
	api.Use(middleware.RateLimiter(1200, time.Minute))

	// Inbounds API
	inbounds := api.Group("/inbounds")
	a.inboundController = NewInboundController(inbounds)

	// Server API
	server := api.Group("/server")
	a.serverController = NewServerController(server)

	NewCustomGeoController(api.Group("/custom-geo"), customGeo)

	// 流量商店经营数据
	a.shopController = NewShopController(api.Group("/shop"))

	// 三网延迟监测（城市 × 电信/联通/移动 的延迟与丢包，保留 30 天）
	NewLatencyController(api.Group("/latency"))

	// 服务器自身指标曲线（CPU/内存/磁盘/网络/进程/连接数，保留 7 天）
	NewSysmonController(api.Group("/sysmon"))

	// Remote management API (uses API key auth, not session)
	remote := g.Group("/panel/remote")
	remote.Use(middleware.ApiKeyAuth())
	NewRemoteController(remote)

	// Extra routes
	// POST (not GET): this has a visible side effect (it pushes the database to
	// Telegram), so it must never be reachable from a link, image or top-level
	// navigation that carries the session cookie.
	api.POST("/backuptotgbot", a.BackuptoTgbot)

	// BufPay 支付回调：由 BufPay 服务器直接访问，不能要求登录态，
	// 安全性由 MD5 签名 + 金额比对保证，所以放在 api 组之外注册。
	g.POST("/panel/api/shop/bufpay/notify", a.shopController.BufPayNotify)
	// 自建第四方收款的回调：同样免登录，靠 MD5 签名校验
	g.POST("/panel/api/shop/selfpay/notify", a.shopController.SelfPayNotify)

	// 家宽侧探针上报：探针没有登录态，靠 X-Probe-Token 认。
	// 由它上报「业务端口通不通」，面板据此判定 IP/TCP 是否被封锁。
	g.POST("/panel/api/inbounds/vpsProbe", a.inboundController.VPSProbeReport)
}

// BackuptoTgbot sends a backup of the panel data to Telegram bot admins.
func (a *APIController) BackuptoTgbot(c *gin.Context) {
	a.Tgbot.SendBackupToAdmins()
}
