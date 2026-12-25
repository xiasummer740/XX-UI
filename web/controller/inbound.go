package controller

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/XiaSummer740/XX-UI/database/model"
	"github.com/XiaSummer740/XX-UI/logger"
	"github.com/XiaSummer740/XX-UI/web/service"
	"github.com/XiaSummer740/XX-UI/web/session"
	"github.com/XiaSummer740/XX-UI/web/websocket"

	"github.com/gin-gonic/gin"
)

// InboundController handles HTTP requests related to Xray inbounds management.
type InboundController struct {
	inboundService service.InboundService
	xrayService    service.XrayService
}

// NewInboundController creates a new InboundController and sets up its routes.
func NewInboundController(g *gin.RouterGroup) *InboundController {
	a := &InboundController{}
	a.initRouter(g)
	return a
}

// initRouter initializes the routes for inbound-related operations.
func (a *InboundController) initRouter(g *gin.RouterGroup) {

	g.GET("/list", a.getInbounds)
	g.GET("/get/:id", a.getInbound)
	g.GET("/getClientTraffics/:email", a.getClientTraffics)
	g.GET("/getClientTrafficsById/:id", a.getClientTrafficsById)

	g.POST("/add", a.addInbound)
	g.POST("/del/:id", a.delInbound)
	g.POST("/update/:id", a.updateInbound)
	g.POST("/clientIps/:email", a.getClientIps)
	g.POST("/clearClientIps/:email", a.clearClientIps)
	g.POST("/addClient", a.addInboundClient)
	g.POST("/:id/copyClients", a.copyInboundClients)
	g.POST("/:id/delClient/:clientId", a.delInboundClient)
	g.POST("/updateClient/:clientId", a.updateInboundClient)
	g.POST("/:id/resetClientTraffic/:email", a.resetClientTraffic)
	g.POST("/resetAllTraffics", a.resetAllTraffics)
	g.POST("/resetAllClientTraffics/:id", a.resetAllClientTraffics)
	g.POST("/delDepletedClients/:id", a.delDepletedClients)
	g.POST("/import", a.importInbound)
	g.POST("/exportAllInbounds", a.exportAllInbounds)
	g.POST("/batchGenerate", a.batchGenerate)
	g.POST("/generateProtocol", a.generateProtocol)
	g.POST("/onlines", a.onlines)
	g.POST("/lastOnline", a.lastOnline)
	g.POST("/traffic24h", a.traffic24h)
	g.POST("/clientIpFamily", a.clientIpFamily)
	g.POST("/updateClientTraffic/:email", a.updateClientTraffic)
	g.POST("/:id/delClientByEmail/:email", a.delInboundClientByEmail)
	g.POST("/checkPort", a.checkPort)
	g.POST("/checkRemotePort", a.checkRemotePort)
	g.POST("/health", a.checkHealth)
	// 自动配置：生成一套当前环境最优的 VLESS+REALITY 配置供前端预填
	g.POST("/suggestReality", a.suggestReality)
	// 同步防火墙：把启用入站的端口在 ufw 里补齐放行
	g.POST("/syncFirewall", a.syncFirewall)
	// 失效规则体检 / 清理：只碰本面板自己加的规则，四道闸见 service/firewall.go
	g.POST("/firewallCleanupPlan", a.firewallCleanupPlan)
	g.POST("/firewallCleanupApply", a.firewallCleanupApply)
	// 整机流量用量：套餐额度 / 本周期已用 / 阈值 / 剩余天数
	g.POST("/vpsUsage", a.vpsUsage)
	g.POST("/vpsUsageBase", a.vpsUsageBase)
	// IP/TCP 封锁监测：前端读状态（写入由外部探针走免登录的 /vpsProbe）
	g.POST("/vpsProbeStatus", a.vpsProbeStatus)
	g.POST("/vpsProbeToken", a.vpsProbeToken)
	// 全球可达性：check-host 十几个国家连同一端口，海外全绿/中国全红一目了然
	g.POST("/globalProbe", a.globalProbe)
	// 面板自主诊断：本机监听 / 防火墙 / 家宽反向 ping / VPS 出口，探针失联时区分「封锁」还是「本地问题」
	g.POST("/selfCheck", a.selfCheck)
	// 入站体检：一次性查出「为什么连不上」，并支持按项修复
	g.POST("/audit", a.auditInbounds)
	g.POST("/probeState", a.probeState)
	g.GET("/healthReport", a.healthReport)
	g.POST("/auditFix", a.auditFix)
	g.POST("/applyTrafficReset", a.applyTrafficReset)
	g.GET("/trafficHistory", a.getTrafficHistory)
	g.GET("/chainProxy/:id", a.getChainProxy)
	g.POST("/chainProxy/testConnection", a.testChainProxy)
	g.POST("/chainProxy/:id", a.updateChainProxy)
	g.POST("/chainProxy/toggle/:id", a.toggleChainProxy)
	g.DELETE("/chainProxy/:id", a.deleteChainProxy)
}

type CopyInboundClientsRequest struct {
	SourceInboundID int      `form:"sourceInboundId" json:"sourceInboundId"`
	ClientEmails    []string `form:"clientEmails" json:"clientEmails"`
	Flow            string   `form:"flow" json:"flow"`
}

// getInbounds retrieves the list of inbounds for the logged-in user.
func (a *InboundController) getInbounds(c *gin.Context) {
	user := session.GetLoginUser(c)
	inbounds, err := a.inboundService.GetInbounds(user.Id)
	if err != nil {
		jsonMsg(c, I18nWeb(c, "pages.inbounds.toasts.obtain"), err)
		return
	}
	jsonObj(c, inbounds, nil)
}

// getInbound retrieves a specific inbound by its ID.
func (a *InboundController) getInbound(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		jsonMsg(c, I18nWeb(c, "get"), err)
		return
	}
	inbound, err := a.inboundService.GetInbound(id)
	if err != nil {
		jsonMsg(c, I18nWeb(c, "pages.inbounds.toasts.obtain"), err)
		return
	}
	jsonObj(c, inbound, nil)
}

// getClientTraffics retrieves client traffic information by email.
func (a *InboundController) getClientTraffics(c *gin.Context) {
	email := c.Param("email")
	clientTraffics, err := a.inboundService.GetClientTrafficByEmail(email)
	if err != nil {
		jsonMsg(c, I18nWeb(c, "pages.inbounds.toasts.trafficGetError"), err)
		return
	}
	jsonObj(c, clientTraffics, nil)
}

// getClientTrafficsById retrieves client traffic information by inbound ID.
func (a *InboundController) getClientTrafficsById(c *gin.Context) {
	id := c.Param("id")
	clientTraffics, err := a.inboundService.GetClientTrafficByID(id)
	if err != nil {
		jsonMsg(c, I18nWeb(c, "pages.inbounds.toasts.trafficGetError"), err)
		return
	}
	jsonObj(c, clientTraffics, nil)
}

// addInbound creates a new inbound configuration.
func (a *InboundController) addInbound(c *gin.Context) {
	inbound := &model.Inbound{}
	err := c.ShouldBind(inbound)
	if err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}
	user := session.GetLoginUser(c)
	inbound.UserId = user.Id
	if inbound.Listen == "" || inbound.Listen == "0.0.0.0" || inbound.Listen == "::" || inbound.Listen == "::0" {
		inbound.Tag = fmt.Sprintf("inbound-%v", inbound.Port)
	} else {
		inbound.Tag = fmt.Sprintf("inbound-%v:%v", inbound.Listen, inbound.Port)
	}

	inbound, needRestart, err := a.inboundService.AddInbound(inbound)
	if err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}
	jsonMsgObj(c, I18nWeb(c, "pages.inbounds.toasts.inboundCreateSuccess"), inbound, nil)
	if needRestart {
		a.xrayService.SetToNeedRestart()
	}
	// Broadcast inbounds update via WebSocket
	inbounds, _ := a.inboundService.GetInbounds(user.Id)
	websocket.BroadcastInbounds(inbounds)
}

// delInbound deletes an inbound configuration by its ID.
func (a *InboundController) delInbound(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}
	needRestart, err := a.inboundService.DelInbound(id)
	if err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}
	jsonMsgObj(c, I18nWeb(c, "pages.inbounds.toasts.inboundDeleteSuccess"), id, nil)
	if needRestart {
		a.xrayService.SetToNeedRestart()
	}
	// Broadcast inbounds update via WebSocket
	user := session.GetLoginUser(c)
	inbounds, _ := a.inboundService.GetInbounds(user.Id)
	websocket.BroadcastInbounds(inbounds)
}

// updateInbound updates an existing inbound configuration.
func (a *InboundController) updateInbound(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}
	inbound := &model.Inbound{
		Id: id,
	}
	err = c.ShouldBind(inbound)
	if err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}
	logger.Infof("[DEBUG] updateInbound: id=%d allowRemote=%v deviceLimit=%d", inbound.Id, inbound.AllowRemote, inbound.DeviceLimit)
	_, needRestart, err := a.inboundService.UpdateInbound(inbound)
	if err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}
	// Use jsonMsg (without obj) instead of jsonMsgObj to avoid potential serialization
	// issues with the Inbound struct (e.g., ClientStats nil slice, Protocol custom type).
	// The inbound object returned by UpdateInbound is the ShouldBind parameter which may
	// have incomplete fields. A simple success message is sufficient for the frontend.
	jsonMsg(c, I18nWeb(c, "pages.inbounds.toasts.inboundUpdateSuccess"), nil)
	if needRestart {
		a.xrayService.SetToNeedRestart()
	}
	// Broadcast inbounds update via WebSocket
	user := session.GetLoginUser(c)
	inbounds, _ := a.inboundService.GetInbounds(user.Id)
	websocket.BroadcastInbounds(inbounds)
}

// getClientIps retrieves the IP addresses associated with a client by email.
func (a *InboundController) getClientIps(c *gin.Context) {
	email := c.Param("email")

	ips, err := a.inboundService.GetInboundClientIps(email)
	if err != nil || ips == "" {
		jsonObj(c, "No IP Record", nil)
		return
	}

	// Prefer returning a normalized string list for consistent UI rendering
	type ipWithTimestamp struct {
		IP        string `json:"ip"`
		Timestamp int64  `json:"timestamp"`
	}

	var ipsWithTime []ipWithTimestamp
	if err := json.Unmarshal([]byte(ips), &ipsWithTime); err == nil && len(ipsWithTime) > 0 {
		formatted := make([]string, 0, len(ipsWithTime))
		for _, item := range ipsWithTime {
			if item.IP == "" {
				continue
			}
			if item.Timestamp > 0 {
				ts := time.Unix(item.Timestamp, 0).Local().Format("2006-01-02 15:04:05")
				formatted = append(formatted, fmt.Sprintf("%s (%s)", item.IP, ts))
				continue
			}
			formatted = append(formatted, item.IP)
		}
		jsonObj(c, formatted, nil)
		return
	}

	var oldIps []string
	if err := json.Unmarshal([]byte(ips), &oldIps); err == nil && len(oldIps) > 0 {
		jsonObj(c, oldIps, nil)
		return
	}

	// If parsing fails, return as string
	jsonObj(c, ips, nil)
}

// clearClientIps clears the IP addresses for a client by email.
func (a *InboundController) clearClientIps(c *gin.Context) {
	email := c.Param("email")

	err := a.inboundService.ClearClientIps(email)
	if err != nil {
		jsonMsg(c, I18nWeb(c, "pages.inbounds.toasts.updateSuccess"), err)
		return
	}
	jsonMsg(c, I18nWeb(c, "pages.inbounds.toasts.logCleanSuccess"), nil)
}

// addInboundClient adds a new client to an existing inbound.
func (a *InboundController) addInboundClient(c *gin.Context) {
	data := &model.Inbound{}
	err := c.ShouldBind(data)
	if err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}

	needRestart, err := a.inboundService.AddInboundClient(data)
	if err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}
	jsonMsg(c, I18nWeb(c, "pages.inbounds.toasts.inboundClientAddSuccess"), nil)
	if needRestart {
		a.xrayService.SetToNeedRestart()
	}
}

// copyInboundClients copies clients from source inbound to target inbound.
func (a *InboundController) copyInboundClients(c *gin.Context) {
	targetID, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}

	req := &CopyInboundClientsRequest{}
	err = c.ShouldBind(req)
	if err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}
	if req.SourceInboundID <= 0 {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), fmt.Errorf("invalid source inbound id"))
		return
	}

	result, needRestart, err := a.inboundService.CopyInboundClients(targetID, req.SourceInboundID, req.ClientEmails, req.Flow)
	if err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}
	jsonObj(c, result, nil)
	if needRestart {
		a.xrayService.SetToNeedRestart()
	}
}

// delInboundClient deletes a client from an inbound by inbound ID and client ID.
func (a *InboundController) delInboundClient(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}
	clientId := c.Param("clientId")

	needRestart, err := a.inboundService.DelInboundClient(id, clientId)
	if err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}
	jsonMsg(c, I18nWeb(c, "pages.inbounds.toasts.inboundClientDeleteSuccess"), nil)
	if needRestart {
		a.xrayService.SetToNeedRestart()
	}
}

// updateInboundClient updates a client's configuration in an inbound.
func (a *InboundController) updateInboundClient(c *gin.Context) {
	clientId := c.Param("clientId")

	inbound := &model.Inbound{}
	err := c.ShouldBind(inbound)
	if err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}

	needRestart, err := a.inboundService.UpdateInboundClient(inbound, clientId)
	if err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}
	jsonMsg(c, I18nWeb(c, "pages.inbounds.toasts.inboundClientUpdateSuccess"), nil)
	if needRestart {
		a.xrayService.SetToNeedRestart()
	}
}

// resetClientTraffic resets the traffic counter for a specific client in an inbound.
func (a *InboundController) resetClientTraffic(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}
	email := c.Param("email")

	needRestart, err := a.inboundService.ResetClientTraffic(id, email)
	if err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}
	jsonMsg(c, I18nWeb(c, "pages.inbounds.toasts.resetInboundClientTrafficSuccess"), nil)
	if needRestart {
		a.xrayService.SetToNeedRestart()
	}
}

// resetAllTraffics resets all traffic counters across all inbounds.
func (a *InboundController) resetAllTraffics(c *gin.Context) {
	err := a.inboundService.ResetAllTraffics()
	if err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	} else {
		a.xrayService.SetToNeedRestart()
	}
	jsonMsg(c, I18nWeb(c, "pages.inbounds.toasts.resetAllTrafficSuccess"), nil)
}

// resetAllClientTraffics resets traffic counters for all clients in a specific inbound.
func (a *InboundController) resetAllClientTraffics(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}

	err = a.inboundService.ResetAllClientTraffics(id)
	if err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	} else {
		a.xrayService.SetToNeedRestart()
	}
	jsonMsg(c, I18nWeb(c, "pages.inbounds.toasts.resetAllClientTrafficSuccess"), nil)
}

// importInbound imports one or more inbound configurations from JSON data.
// Supports both a single JSON object and a JSON array for bulk import.
func (a *InboundController) importInbound(c *gin.Context) {
	data := strings.TrimSpace(c.PostForm("data"))
	if data == "" {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), fmt.Errorf("data is empty"))
		return
	}

	user := session.GetLoginUser(c)
	needRestart := false

	// Try parsing as an array first (bulk import)
	var inbounds []*model.Inbound
	if err := json.Unmarshal([]byte(data), &inbounds); err == nil {
		if len(inbounds) == 0 {
			jsonMsg(c, I18nWeb(c, "somethingWentWrong"), fmt.Errorf("import data contains no inbound"))
			return
		}
		var successCount, failCount int
		var lastErr error
		for _, inbound := range inbounds {
			// 数组里可能有 null，直接解引用会 panic
			if inbound == nil {
				failCount++
				continue
			}
			inbound.Id = 0
			inbound.UserId = user.Id
			if inbound.Listen == "" || inbound.Listen == "0.0.0.0" || inbound.Listen == "::" || inbound.Listen == "::0" {
				inbound.Tag = fmt.Sprintf("inbound-%v", inbound.Port)
			} else {
				inbound.Tag = fmt.Sprintf("inbound-%v:%v", inbound.Listen, inbound.Port)
			}
			for index := range inbound.ClientStats {
				inbound.ClientStats[index].Id = 0
				inbound.ClientStats[index].Enable = true
			}
			_, needRestartSingle, err := a.inboundService.AddInbound(inbound)
			if err != nil {
				lastErr = err
				failCount++
				continue
			}
			successCount++
			if needRestartSingle {
				needRestart = true
			}
		}
		if successCount == 0 {
			if lastErr == nil {
				lastErr = fmt.Errorf("all %d inbounds were skipped", failCount)
			}
			jsonMsg(c, I18nWeb(c, "somethingWentWrong"), lastErr)
			return
		}
		msg := fmt.Sprintf("成功导入 %d 条入站规则", successCount)
		if failCount > 0 {
			msg += fmt.Sprintf("，%d 条失败", failCount)
			if lastErr != nil {
				msg += fmt.Sprintf("（原因：%v）", lastErr)
			}
		}
		jsonMsgObj(c, msg, nil, nil)
		if needRestart {
			a.xrayService.SetToNeedRestart()
		}
		return
	}

	// Fallback: single inbound object
	inbound := &model.Inbound{}
	if err := json.Unmarshal([]byte(data), inbound); err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}
	inbound.Id = 0
	inbound.UserId = user.Id
	if inbound.Listen == "" || inbound.Listen == "0.0.0.0" || inbound.Listen == "::" || inbound.Listen == "::0" {
		inbound.Tag = fmt.Sprintf("inbound-%v", inbound.Port)
	} else {
		inbound.Tag = fmt.Sprintf("inbound-%v:%v", inbound.Listen, inbound.Port)
	}

	for index := range inbound.ClientStats {
		inbound.ClientStats[index].Id = 0
		inbound.ClientStats[index].Enable = true
	}

	inbound, needRestartSingle, err := a.inboundService.AddInbound(inbound)
	jsonMsgObj(c, I18nWeb(c, "pages.inbounds.toasts.inboundCreateSuccess"), inbound, err)
	if err == nil && needRestartSingle {
		a.xrayService.SetToNeedRestart()
	}
}

// exportAllInbounds exports all inbound configurations as a JSON array.
func (a *InboundController) exportAllInbounds(c *gin.Context) {
	user := session.GetLoginUser(c)
	inbounds, err := a.inboundService.GetInbounds(user.Id)
	if err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}
	jsonObj(c, inbounds, nil)
}

// batchGenerate generates multiple VLESS+TCP+Reality+Vision inbounds (10 inbounds on ports 44301-44310).
func (a *InboundController) batchGenerate(c *gin.Context) {
	user := session.GetLoginUser(c)

	result, err := a.inboundService.BatchGenerateInbounds(user.Id)
	if err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}

	jsonMsgObj(c, I18nWeb(c, "pages.inbounds.toasts.inboundCreateSuccess"), result, nil)
	if len(result) > 0 {
		a.xrayService.SetToNeedRestart()
		// Broadcast inbounds update via WebSocket
		inbounds, _ := a.inboundService.GetInbounds(user.Id)
		websocket.BroadcastInbounds(inbounds)
	}
}

// generateProtocol generates inbounds based on selected protocol types from the frontend.
func (a *InboundController) generateProtocol(c *gin.Context) {
	user := session.GetLoginUser(c)

	var req struct {
		Protocols  []string `json:"protocols" form:"protocols"`
		Count      int      `json:"count" form:"count"`
		SubId      string   `json:"subId" form:"subId"`
		NamePrefix string   `json:"namePrefix" form:"namePrefix"`
		CertFile   string   `json:"certFile" form:"certFile"`
		KeyFile    string   `json:"keyFile" form:"keyFile"`
	}
	if err := c.ShouldBind(&req); err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}

	if len(req.Protocols) == 0 {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), fmt.Errorf("no protocols selected"))
		return
	}

	if req.Count < 1 || req.Count > 10 {
		req.Count = 3
	}

	if req.NamePrefix == "" {
		req.NamePrefix = "rn"
	}

	result, err := a.inboundService.GenerateProtocolInbounds(user.Id, req.Protocols, req.Count, req.SubId, req.NamePrefix, req.CertFile, req.KeyFile)
	if err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}

	jsonMsgObj(c, I18nWeb(c, "pages.inbounds.toasts.inboundCreateSuccess"), result, nil)
	if len(result) > 0 {
		a.xrayService.SetToNeedRestart()
		inbounds, _ := a.inboundService.GetInbounds(user.Id)
		websocket.BroadcastInbounds(inbounds)
	}
}

// delDepletedClients deletes clients in an inbound who have exhausted their traffic limits.
func (a *InboundController) delDepletedClients(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}
	err = a.inboundService.DelDepletedClients(id)
	if err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}
	jsonMsg(c, I18nWeb(c, "pages.inbounds.toasts.delDepletedClientsSuccess"), nil)
}

// onlines retrieves the list of currently online clients.
func (a *InboundController) onlines(c *gin.Context) {
	jsonObj(c, a.inboundService.GetOnlineClients(), nil)
}

// checkPort checks TCP connectivity to a specified port from the local machine.
func (a *InboundController) checkPort(c *gin.Context) {
	var req struct {
		Port int `json:"port" form:"port"`
	}
	// Use ShouldBind to support both JSON and form-encoded data (axios sends form-encoded)
	if err := c.ShouldBind(&req); err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}
	result := a.inboundService.CheckPort(req.Port)
	jsonObj(c, result, nil)
}

// checkRemotePort checks TCP connectivity to a remote host:port from the server side.
// This is used for latency detection from the server to a remote node.
func (a *InboundController) checkRemotePort(c *gin.Context) {
	var req struct {
		Host string `json:"host" form:"host"`
		Port int    `json:"port" form:"port"`
	}
	if err := c.ShouldBind(&req); err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}
	if req.Host == "" {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), fmt.Errorf("host is required"))
		return
	}
	result := a.inboundService.CheckRemotePort(req.Host, req.Port)
	jsonObj(c, result, nil)
}

// checkHealth 批量返回入站健康状态（是否载入、是否过期、是否超量、最近在线）。
// 请求体可以为空，空即查询全部入站。
func (a *InboundController) checkHealth(c *gin.Context) {
	var req struct {
		Ids []int `json:"ids" form:"ids"`
	}
	// 忽略绑定错误：不带参数时就是查全部
	_ = c.ShouldBind(&req)
	result, err := a.inboundService.CheckInboundHealth(req.Ids)
	jsonObj(c, result, err)
}

// suggestReality 自动生成一套当前环境最优的 VLESS+REALITY+Vision 配置。
// 只返回建议值（端口/偷站目标/密钥/UUID/备注），由前端预填添加入站弹窗，
// 用户只需改备注、流量、到期、用户名、设备限制。
func (a *InboundController) suggestReality(c *gin.Context) {
	dbInbound, suggestion, err := a.inboundService.SuggestRealityInbound(0)
	if err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}
	jsonObj(c, map[string]any{
		"dbInbound":  dbInbound,
		"suggestion": suggestion,
	}, nil)
}

// vpsUsage 返回整台 VPS 在当前计费周期的流量用量（套餐额度、已用、阈值、剩余天数）。
func (a *InboundController) vpsUsage(c *gin.Context) {
	usage, err := a.inboundService.GetVPSUsage()
	jsonObj(c, usage, err)
}

// vpsUsageBase 用厂商后台显示的「本周期已用」校准整机流量采样。
// 本地面板只能从部署/开机那一刻开始计，之前的差额靠这里补一次。
func (a *InboundController) vpsUsageBase(c *gin.Context) {
	var req struct {
		UsedBytes int64   `json:"usedBytes" form:"usedBytes"`
		UsedGB    float64 `json:"usedGB" form:"usedGB"`
	}
	if err := c.ShouldBind(&req); err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}
	used := req.UsedBytes
	if used <= 0 && req.UsedGB > 0 {
		used = int64(req.UsedGB * 1024 * 1024 * 1024)
	}
	if used < 0 {
		used = 0
	}
	base, err := service.SetVPSNetBase(used)
	if err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}
	jsonObj(c, map[string]any{"baseBytes": base, "usedBytes": used}, nil)
}

// vpsProbeStatus 返回外部探针的封锁监测状态（前端轮询）。
// 顺带做一次超时判定：太久没上报就在这里降级成 silent。
func (a *InboundController) vpsProbeStatus(c *gin.Context) {
	var ss service.SettingService
	timeout := ss.GetVPSProbeTimeout()
	st := service.GetVPSProbeStatus(timeout)
	token, _ := ss.GetVPSProbeToken()
	jsonObj(c, map[string]any{
		"status":     st.Status,
		"prevStatus": st.PrevStatus,
		"since":      st.Since,
		"lastAt":     st.LastAt,
		"openPorts":  st.OpenPorts,
		"totalPorts": st.TotalPorts,
		"downTimes":  st.DownTimes,
		"okSec":      st.OkSec,
		"badSec":     st.BadSec,
		"last":       st.Last,
		"history":    st.History,
		"timeout":    timeout,
		"now":        time.Now().Unix(),
		"tokenSet":   strings.TrimSpace(token) != "",
	}, nil)
}

// globalProbe 触发一次全球多点可达性实测（check-host 十几个国家连同一端口）。
// refresh=0 只读缓存（无缓存返回 pending），refresh=1 强制跑一次真实测试。
func (a *InboundController) globalProbe(c *gin.Context) {
	var req struct {
		Host    string `json:"host" form:"host"`
		Port    int    `json:"port" form:"port"`
		Refresh int    `json:"refresh" form:"refresh"`
	}
	_ = c.ShouldBind(&req)
	host, defPort := service.GlobalReachDefaultTarget()
	// 允许管理员显式指定被测 IP（换 IP 后测新 IP 等场景）；只收 IP 字面量，防域名 SSRF。
	if req.Host != "" {
		if ip := net.ParseIP(req.Host); ip != nil {
			host = req.Host
		}
	}
	if host == "" {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), fmt.Errorf("取不到本机公网 IPv4"))
		return
	}
	port := req.Port
	if port <= 0 {
		port = defPort
	}
	if req.Refresh == 0 {
		if r := service.GetGlobalReach(host, port); r != nil {
			jsonObj(c, r, nil)
			return
		}
		jsonObj(c, map[string]any{"pending": true, "host": host, "port": port}, nil)
		return
	}
	// refresh=1：不在这里等实测跑完。check-host 的轮询最坏要一两分钟，
	// 同步等会把浏览器和 gin 一起挂住。有旧图就先给旧图，没有就返回 pending，
	// 后台跑完写缓存，前端轮询 refresh=0 取。
	r, started := service.TriggerGlobalReachability(host, port)
	if r != nil {
		jsonObj(c, r, nil)
		return
	}
	jsonObj(c, map[string]any{"pending": true, "host": host, "port": port, "started": started}, nil)
}

// selfCheck 面板自主诊断：本机监听 / 防火墙 / 家宽反向 ping / VPS 出口。
// 全部在面板进程内完成，不依赖外部探针。探针失联时用于区分「封锁」还是「本地问题」。
func (a *InboundController) selfCheck(c *gin.Context) {
	jsonObj(c, service.RunSelfCheck(), nil)
}

// vpsProbeToken 读取 / 生成 / 设置探针上报令牌。
// 令牌只在登录态下可见，探针用它换一个「无需 session 即可上报」的资格。
func (a *InboundController) vpsProbeToken(c *gin.Context) {
	var req struct {
		Action string `json:"action" form:"action"`
		Token  string `json:"token" form:"token"`
	}
	_ = c.ShouldBind(&req)
	var ss service.SettingService
	switch req.Action {
	case "generate":
		buf := make([]byte, 24)
		if _, err := rand.Read(buf); err != nil {
			jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
			return
		}
		tok := hex.EncodeToString(buf)
		if err := ss.SetVPSProbeToken(tok); err != nil {
			jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
			return
		}
		jsonObj(c, map[string]any{"token": tok}, nil)
	case "set":
		tok := strings.TrimSpace(req.Token)
		if err := ss.SetVPSProbeToken(tok); err != nil {
			jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
			return
		}
		jsonObj(c, map[string]any{"token": tok}, nil)
	case "clear":
		_ = ss.SetVPSProbeToken("")
		jsonObj(c, map[string]any{"token": ""}, nil)
	default:
		tok, _ := ss.GetVPSProbeToken()
		jsonObj(c, map[string]any{"token": tok}, nil)
	}
}

// VPSProbeReport 接收外部探针（家宽侧软路由）的上报。
//
// 这条路由注册在 session 组之外：探针没有登录态，只能靠 X-Probe-Token 认。
// 上报成功这件事本身即证明「面板端口此刻可达」，因此判定的是
// 「管理面可达的前提下业务端口通不通」，见 service/vpsprobe.go 的说明。
func (a *InboundController) VPSProbeReport(c *gin.Context) {
	tok := c.GetHeader("X-Probe-Token")
	if tok == "" {
		tok = c.Query("token")
	}
	if !service.VPSProbeTokenMatch(tok) {
		c.JSON(http.StatusUnauthorized, gin.H{"success": false, "msg": "probe token rejected"})
		return
	}
	var r service.VPSProbeReport
	if err := c.ShouldBindJSON(&r); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "msg": err.Error()})
		return
	}
	if len(r.Ports) > 64 {
		r.Ports = r.Ports[:64]
	}
	st, changed := service.RecordVPSProbe(&r)
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"obj": gin.H{
			"status":   st.Status,
			"changed":  changed,
			"open":     st.OpenPorts,
			"total":    st.TotalPorts,
			"serverAt": time.Now().Unix(),
		},
	})
}

// auditInbounds 对全部入站做体检（启用/监听/防火墙/REALITY 公钥/链接字段/subId/运行时配置/偷站目标）。
// probeState 返回各节点最近一次「真实可用」实测结果 + 外部多点实测延迟。
func (a *InboundController) probeState(c *gin.Context) {
	jsonObj(c, a.inboundService.ProbeState(), nil)
}

// healthReport 返回最近一次「自动体检」的结果（每天跑一次）。
func (a *InboundController) healthReport(c *gin.Context) {
	jsonObj(c, a.inboundService.HealthReportSnapshot(), nil)
}

func (a *InboundController) auditInbounds(c *gin.Context) {
	result, err := a.inboundService.CheckInboundsHealth()
	jsonObj(c, result, err)
}

// auditFix 修复单个入站的某一类问题；需要时顺带重启 xray。
func (a *InboundController) auditFix(c *gin.Context) {
	var req struct {
		Id     int    `json:"id" form:"id"`
		FixKey string `json:"fixKey" form:"fixKey"`
	}
	if err := c.ShouldBind(&req); err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}
	msg, needRestart, err := a.inboundService.FixInboundIssue(req.Id, req.FixKey)
	if err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}
	if needRestart {
		if rerr := a.xrayService.RestartXray(true); rerr != nil {
			jsonMsg(c, msg+"（xray 重启失败: "+rerr.Error()+"）", nil)
			return
		}
	}
	jsonMsg(c, msg, nil)
}

// syncFirewall 把所有启用入站的端口在系统防火墙（ufw）里补齐放行。
// x-ui 不会自动改防火墙，漏放行时表现为“入站在跑、客户端连不上”，
// 这个方法给面板一个一键纠正的入口。
func (a *InboundController) syncFirewall(c *gin.Context) {
	result, err := a.inboundService.SyncFirewallPorts()
	jsonObj(c, result, err)
}

// firewallCleanupPlan 体检 ufw 里的失效放行规则，只读不改。
// 返回 auto（本面板自己加的，可安全删）与 needReview（无本面板标记，需人工确认）两组。
func (a *InboundController) firewallCleanupPlan(c *gin.Context) {
	plan, err := a.inboundService.FirewallCleanupPlan()
	jsonObj(c, plan, err)
}

// firewallCleanupApply 执行清理。不传 specs 表示清理全部 auto 项。
// 服务端会重跑一次体检再删，不信任前端传来的清单。
func (a *InboundController) firewallCleanupApply(c *gin.Context) {
	var req struct {
		Specs []string `json:"specs" form:"specs"`
	}
	_ = c.ShouldBind(&req)
	deleted, failed, err := a.inboundService.FirewallCleanupApply(req.Specs)
	if err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}
	jsonObj(c, map[string]any{"deleted": deleted, "failed": failed}, nil)
}

// applyTrafficReset 把流量重置策略批量套用到所有入站。
// 改了 VPS 重置日之后，用它一次性纠正历史入站，不必逐个点。
func (a *InboundController) applyTrafficReset(c *gin.Context) {
	var req struct {
		Method   string `json:"method" form:"method"`
		ResetDay int    `json:"resetDay" form:"resetDay"`
	}
	_ = c.ShouldBind(&req)
	count, err := a.inboundService.ApplyTrafficResetToAll(req.Method, req.ResetDay)
	if err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}
	jsonObj(c, map[string]any{"updated": count}, nil)
}

// getTrafficHistory 查询流量重置的历史快照。
// email 为空表示该入站的合计；传入 email 则查该客户端的逐月记录。
func (a *InboundController) getTrafficHistory(c *gin.Context) {
	inboundId, _ := strconv.Atoi(c.Query("inboundId"))
	email := c.Query("email")
	limit, _ := strconv.Atoi(c.Query("limit"))
	rows, err := a.inboundService.GetTrafficHistory(inboundId, email, limit)
	jsonObj(c, rows, err)
}

// lastOnline retrieves the last online timestamps for clients.
func (a *InboundController) lastOnline(c *gin.Context) {
	data, err := a.inboundService.GetClientsLastOnline()
	jsonObj(c, data, err)
}

// traffic24h 返回每个客户端最近 24 小时的流量合计（字节，上行+下行）。
// 数据来自按小时累计的 client_traffic_hourly 表，面板在客户端行里显示成「近24h」。
func (a *InboundController) traffic24h(c *gin.Context) {
	data, err := a.inboundService.GetClientsTraffic24h()
	jsonObj(c, data, err)
}

// updateClientTraffic updates the traffic statistics for a client by email.
func (a *InboundController) updateClientTraffic(c *gin.Context) {
	email := c.Param("email")

	// Define the request structure for traffic update
	type TrafficUpdateRequest struct {
		Upload   int64 `json:"upload" form:"upload"`
		Download int64 `json:"download" form:"download"`
	}

	var request TrafficUpdateRequest
	err := c.ShouldBind(&request)
	if err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}

	err = a.inboundService.UpdateClientTrafficByEmail(email, request.Upload, request.Download)
	if err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}

	jsonMsg(c, I18nWeb(c, "pages.inbounds.toasts.inboundClientUpdateSuccess"), nil)
}

// ChainProxyConfig represents the chain proxy configuration stored in Inbound.ChainProxy
type ChainProxyConfig struct {
	Protocol string `json:"protocol" form:"protocol"`
	Address  string `json:"address" form:"address"`
	Port     int    `json:"port" form:"port"`
	User     string `json:"user,omitempty" form:"user"`
	Password string `json:"password,omitempty" form:"password"`
}

// getChainProxy retrieves the chain proxy configuration for an inbound.
func (a *InboundController) getChainProxy(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		jsonMsg(c, "Invalid inbound ID", err)
		return
	}
	inbound, err := a.inboundService.GetInbound(id)
	if err != nil {
		jsonMsg(c, "Inbound not found", err)
		return
	}
	cfg := &ChainProxyConfig{}
	if inbound.ChainProxy != "" {
		if err := json.Unmarshal([]byte(inbound.ChainProxy), cfg); err != nil {
			// Not a valid JSON config — return empty
			cfg = &ChainProxyConfig{}
		}
	}
	jsonObj(c, cfg, nil)
}

// updateChainProxy updates the chain proxy configuration for an inbound.
func (a *InboundController) updateChainProxy(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		jsonMsg(c, "Invalid inbound ID", err)
		return
	}
	var cfg struct {
		ChainProxyConfig
		EnableChainProxy bool `json:"enableChainProxy" form:"enableChainProxy"`
	}
	if err := c.ShouldBind(&cfg); err != nil {
		jsonMsg(c, "Invalid request body", err)
		return
	}
	// Validate: address and port required
	if cfg.Address == "" || cfg.Port == 0 {
		jsonMsg(c, "Address and port are required", nil)
		return
	}
	if cfg.Protocol == "" {
		cfg.Protocol = "socks" // default
	}
	raw, _ := json.Marshal(cfg.ChainProxyConfig)
	needRestart, err := a.inboundService.UpdateInboundChainProxy(id, string(raw), cfg.EnableChainProxy)
	if err != nil {
		jsonMsg(c, "Failed to update chain proxy", err)
		return
	}
	jsonMsg(c, "Chain proxy updated", nil)
	if needRestart {
		a.xrayService.SetToNeedRestart()
	}
}

// testChainProxy tests a chain proxy at the protocol level (see
// InboundService.TestChainProxy): a plain port check cannot tell a wrong
// password or a non-proxy service apart from a working proxy.
func (a *InboundController) testChainProxy(c *gin.Context) {
	var req struct {
		Protocol string `json:"protocol" form:"protocol"`
		Address  string `json:"address" form:"address"`
		Port     int    `json:"port" form:"port"`
		User     string `json:"user" form:"user"`
		Password string `json:"password" form:"password"`
	}
	if err := c.ShouldBind(&req); err != nil {
		jsonMsg(c, "Invalid request body", err)
		return
	}
	if req.Address == "" || req.Port == 0 {
		jsonMsg(c, "Address and port are required", nil)
		return
	}
	result := a.inboundService.TestChainProxy(req.Protocol, req.Address, req.Port, req.User, req.Password)
	jsonObj(c, result, nil)
}

// toggleChainProxy enables or disables the chain proxy for an inbound.
func (a *InboundController) toggleChainProxy(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		jsonMsg(c, "Invalid inbound ID", err)
		return
	}
	var req struct {
		Enable bool `json:"enable" form:"enable"`
	}
	if err := c.ShouldBind(&req); err != nil {
		jsonMsg(c, "Invalid request body", err)
		return
	}
	needRestart, err := a.inboundService.ToggleChainProxy(id, req.Enable)
	if err != nil {
		jsonMsg(c, "Failed to toggle chain proxy", err)
		return
	}
	jsonMsg(c, "Chain proxy toggled", nil)
	if needRestart {
		a.xrayService.SetToNeedRestart()
	}
}

// deleteChainProxy removes the chain proxy configuration for an inbound.
func (a *InboundController) deleteChainProxy(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		jsonMsg(c, "Invalid inbound ID", err)
		return
	}
	needRestart, err := a.inboundService.DeleteChainProxy(id)
	if err != nil {
		jsonMsg(c, "Failed to delete chain proxy", err)
		return
	}
	jsonMsg(c, "Chain proxy deleted", nil)
	if needRestart {
		a.xrayService.SetToNeedRestart()
	}
}

// delInboundClientByEmail deletes a client from an inbound by email address.
func (a *InboundController) delInboundClientByEmail(c *gin.Context) {
	inboundId, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		jsonMsg(c, "Invalid inbound ID", err)
		return
	}

	email := c.Param("email")
	needRestart, err := a.inboundService.DelInboundClientByEmail(inboundId, email)
	if err != nil {
		jsonMsg(c, "Failed to delete client by email", err)
		return
	}

	jsonMsg(c, "Client deleted successfully", nil)
	if needRestart {
		a.xrayService.SetToNeedRestart()
	}
}

// clientIpFamily 返回每个客户端最近走的是 IPv4 还是 IPv6（依据面板记录的 IP 日志）。
func (a *InboundController) clientIpFamily(c *gin.Context) {
	data, err := a.inboundService.GetClientsIPFamily()
	jsonObj(c, data, err)
}
