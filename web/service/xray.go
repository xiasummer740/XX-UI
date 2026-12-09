package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"runtime"
	"strconv"
	"sync"

	"github.com/XiaSummer740/XX-UI/logger"
	"github.com/XiaSummer740/XX-UI/util/json_util"
	"github.com/XiaSummer740/XX-UI/xray"

	"go.uber.org/atomic"
)

var (
	p                 *xray.Process
	lock              sync.Mutex
	isNeedXrayRestart atomic.Bool // Indicates that restart was requested for Xray
	isManuallyStopped atomic.Bool // Indicates that Xray was stopped manually from the panel
	result            string
)

// XrayService provides business logic for Xray process management.
// It handles starting, stopping, restarting Xray, and managing its configuration.
type XrayService struct {
	inboundService InboundService
	settingService SettingService
	xrayAPI        xray.XrayAPI
}

// IsXrayRunning checks if the Xray process is currently running.
func (s *XrayService) IsXrayRunning() bool {
	return p != nil && p.IsRunning()
}

// GetXrayErr returns the error from the Xray process, if any.
func (s *XrayService) GetXrayErr() error {
	if p == nil {
		return nil
	}

	err := p.GetErr()
	if err == nil {
		return nil
	}

	if runtime.GOOS == "windows" && err.Error() == "exit status 1" {
		// exit status 1 on Windows means that Xray process was killed
		// as we kill process to stop in on Windows, this is not an error
		return nil
	}

	return err
}

// GetXrayResult returns the result string from the Xray process.
func (s *XrayService) GetXrayResult() string {
	if result != "" {
		return result
	}
	if s.IsXrayRunning() {
		return ""
	}
	if p == nil {
		return ""
	}

	result = p.GetResult()

	if runtime.GOOS == "windows" && result == "exit status 1" {
		// exit status 1 on Windows means that Xray process was killed
		// as we kill process to stop in on Windows, this is not an error
		return ""
	}

	return result
}

// GetXrayVersion returns the version of the running Xray process.
func (s *XrayService) GetXrayVersion() string {
	if p == nil {
		return "Unknown"
	}
	return p.GetVersion()
}

// RemoveIndex removes an element at the specified index from a slice.
// Returns a new slice with the element removed.
func RemoveIndex(s []any, index int) []any {
	return append(s[:index], s[index+1:]...)
}

// GetXrayConfig retrieves and builds the Xray configuration from settings and inbounds.
func (s *XrayService) GetXrayConfig() (*xray.Config, error) {
	templateConfig, err := s.settingService.GetXrayConfigTemplate()
	if err != nil {
		return nil, err
	}

	xrayConfig := &xray.Config{}
	err = json.Unmarshal([]byte(templateConfig), xrayConfig)
	if err != nil {
		return nil, err
	}

	s.inboundService.AddTraffic(nil, nil)

	// =================================================================
	// 动态限速核心逻辑 - 第一步: 收集所有非零限速值
	// =================================================================
	uniqueSpeeds := make(map[int]bool)
	btAllowEmails := []string{}
	inbounds, err := s.inboundService.GetAllInbounds()
	if err != nil {
		return nil, err
	}
	for _, inbound := range inbounds {
		if !inbound.Enable {
			continue
		}
		// get settings clients
		settings := map[string]any{}
		_ = json.Unmarshal([]byte(inbound.Settings), &settings)
		clients, ok := settings["clients"].([]any)
		if ok {
			// Fast O(N) lookup map for client traffic enablement
			clientStats := inbound.ClientStats
			enableMap := make(map[string]bool, len(clientStats))
			for _, clientTraffic := range clientStats {
				enableMap[clientTraffic.Email] = clientTraffic.Enable
			}

			// =============================================================
			// 动态限速核心逻辑 - 第二步: 从数据库读取 SpeedLimit，收集非零值
			// =============================================================
			speedByEmail := make(map[string]int)
			dbClients, _ := s.inboundService.GetClients(inbound)
			for _, dbClient := range dbClients {
				if dbClient.SpeedLimit > 0 {
					uniqueSpeeds[dbClient.SpeedLimit] = true
					if dbClient.Email != "" {
						speedByEmail[dbClient.Email] = dbClient.SpeedLimit
					}
				}
				// 收集允许 BT 的客户端邮箱，用于生成 BT 白名单路由规则
				if dbClient.AllowBt && dbClient.Email != "" {
					btAllowEmails = append(btAllowEmails, dbClient.Email)
				}
			}

			// filter and clean clients
			var final_clients []any
			for _, client := range clients {
				c, ok := client.(map[string]any)
				if !ok {
					continue
				}

				email, _ := c["email"].(string)

				// check users active or not via stats
				if enable, exists := enableMap[email]; exists && !enable {
					logger.Infof("Remove Inbound User %s due to expiration or traffic limit", email)
					continue
				}

				// check manual disabled flag
				if manualEnable, ok := c["enable"].(bool); ok && !manualEnable {
					continue
				}

				// 动态限速核心逻辑 - 第三步: 设置客户端 level（对应 policy 中的限速级别）
				if speed, exists := speedByEmail[email]; exists && speed > 0 {
					c["level"] = speed
				} else {
					c["level"] = 0
				}

				// clear client config for additional parameters
				for key := range c {
					if key != "email" && key != "id" && key != "password" && key != "flow" && key != "method" && key != "auth" && key != "level" {
						delete(c, key)
					}
					if flow, ok := c["flow"].(string); ok && flow == "xtls-rprx-vision-udp443" {
						c["flow"] = "xtls-rprx-vision"
					}
				}
				final_clients = append(final_clients, any(c))
			}

			settings["clients"] = final_clients
			modifiedSettings, err := json.MarshalIndent(settings, "", "  ")
			if err != nil {
				return nil, err
			}

			inbound.Settings = string(modifiedSettings)
		}

		if len(inbound.StreamSettings) > 0 {
			// Unmarshal stream JSON
			var stream map[string]any
			_ = json.Unmarshal([]byte(inbound.StreamSettings), &stream)

			// Remove the "settings" field under "tlsSettings" and "realitySettings"
			tlsSettings, ok1 := stream["tlsSettings"].(map[string]any)
			realitySettings, ok2 := stream["realitySettings"].(map[string]any)
			if ok1 || ok2 {
				if ok1 {
					delete(tlsSettings, "settings")
				} else if ok2 {
					delete(realitySettings, "settings")
				}
			}

			delete(stream, "externalProxy")

			newStream, err := json.MarshalIndent(stream, "", "  ")
			if err != nil {
				return nil, err
			}
			inbound.StreamSettings = string(newStream)
		}

		// Inject chain proxy by dynamically creating an outbound and
		// adding a routing rule that sends this inbound's traffic through it.
		// NOTE: We use a routing rule (inboundTag → outboundTag) instead of
		// sockopt.dialerProxy because dialerProxy behaviour is unreliable
		// across Xray versions, especially with VLESS/TLS inbounds.
		if inbound.ChainProxy != "" && inbound.EnableChainProxy {
			var cp struct {
				Protocol string `json:"protocol"`
				Address  string `json:"address"`
				Port     int    `json:"port"`
				User     string `json:"user,omitempty"`
				Password string `json:"password,omitempty"`
			}
			if err := json.Unmarshal([]byte(inbound.ChainProxy), &cp); err == nil && cp.Address != "" && cp.Port > 0 {
				// Build a dynamic outbound for the chain proxy with a unique tag per inbound.
				// Each inbound gets its own outbound so different inbounds can use different destinations.
				outboundTag := fmt.Sprintf("chain_proxy_out_%d", inbound.Id)
				outbound := buildChainProxyOutbound(cp, outboundTag)

				// Append outbound to xrayConfig.OutboundConfigs
				var outbounds []any
				if err := json.Unmarshal([]byte(xrayConfig.OutboundConfigs), &outbounds); err == nil {
					outbounds = append(outbounds, outbound)
					if newOutbounds, err := json.Marshal(outbounds); err == nil {
						xrayConfig.OutboundConfigs = json_util.RawMessage(string(newOutbounds))
					}
				}

				// Add a routing rule: traffic from this inbound → chain_proxy_out_{id}
				var routing map[string]any
				if err := json.Unmarshal([]byte(xrayConfig.RouterConfig), &routing); err == nil {
					rules, _ := routing["rules"].([]any)
					chainRule := map[string]any{
						"type":        "field",
						"inboundTag":  []string{inbound.Tag},
						"outboundTag": outboundTag,
					}
					// Insert after the first rule (API rule) so API traffic is unaffected
					if len(rules) > 1 {
						rules = append(rules[:1], append([]any{chainRule}, rules[1:]...)...)
					} else {
						rules = append(rules, chainRule)
					}
					routing["rules"] = rules
					if newRouting, err := json.Marshal(routing); err == nil {
						xrayConfig.RouterConfig = json_util.RawMessage(string(newRouting))
					}
				}
			}
		}

		inboundConfig := inbound.GenXrayInboundConfig()
		xrayConfig.InboundConfigs = append(xrayConfig.InboundConfigs, *inboundConfig)
	}

	// =================================================================
	// 动态 BT 白名单：allowBt=true 的客户端跳过全局 bittorrent 屏蔽，直连放行
	// =================================================================
	if len(btAllowEmails) > 0 {
		xrayConfig.RouterConfig = buildBtAllowRouting(xrayConfig.RouterConfig, xrayConfig.OutboundConfigs, btAllowEmails)
	}

	// =================================================================
	// 动态限速核心逻辑 - 第四步: 根据收集到的限速值，动态生成 Policy Levels
	// =================================================================
	if len(uniqueSpeeds) > 0 {
		var finalPolicy map[string]any
		if xrayConfig.Policy != nil {
			json.Unmarshal([]byte(xrayConfig.Policy), &finalPolicy)
		}
		if finalPolicy == nil {
			finalPolicy = make(map[string]any)
		}

		var policyLevels map[string]any
		if levels, ok := finalPolicy["levels"].(map[string]any); ok {
			policyLevels = levels
		} else {
			policyLevels = make(map[string]any)
		}

		// 确保 level 0 策略完整（统计功能必需）
		var level0 map[string]any
		if l0, ok := policyLevels["0"].(map[string]any); ok {
			level0 = l0
		} else {
			level0 = make(map[string]any)
		}
		level0["handshake"] = 4
		level0["connIdle"] = 300
		level0["uplinkOnly"] = 0
		level0["downlinkOnly"] = 0
		level0["statsUserUplink"] = true
		level0["statsUserDownlink"] = true
		level0["statsUserOnline"] = true
		policyLevels["0"] = level0

		// 为每个独立的限速值创建对应的 policy level
		// level 的值 = speedLimit 的值（KB/s）
		// uplinkOnly/downlinkOnly 的单位是 KB/s，与 speedLimit 一致
		for speed := range uniqueSpeeds {
			policyLevels[strconv.Itoa(speed)] = map[string]any{
				"handshake":         4,
				"connIdle":          300,
				"uplinkOnly":        speed,
				"downlinkOnly":      speed,
				"statsUserUplink":   true,
				"statsUserDownlink": true,
				"statsUserOnline":   true,
			}
		}

		finalPolicy["levels"] = policyLevels
		if newPolicy, err := json.Marshal(finalPolicy); err == nil {
			xrayConfig.Policy = json_util.RawMessage(string(newPolicy))
		}
	}

	return xrayConfig, nil
}

// buildChainProxyOutbound builds an outbound config map for the chain proxy.
// Currently supports: socks, http.
// The returned map can be serialized to JSON and appended to xrayConfig.OutboundConfigs.
func buildChainProxyOutbound(cp struct {
	Protocol string `json:"protocol"`
	Address  string `json:"address"`
	Port     int    `json:"port"`
	User     string `json:"user,omitempty"`
	Password string `json:"password,omitempty"`
}, tag string) map[string]any {
	outbound := map[string]any{
		"tag":      tag,
		"protocol": cp.Protocol,
	}

	switch cp.Protocol {
	case "socks", "http":
		// supported protocols
	default:
		logger.Warningf("[ChainProxy] Unsupported protocol %q for dynamic outbound, falling back to socks", cp.Protocol)
		outbound["protocol"] = "socks"
	}
	server := map[string]any{
		"address": cp.Address,
		"port":    cp.Port,
	}
	if cp.User != "" {
		user := map[string]any{
			"user": cp.User,
		}
		if cp.Password != "" {
			user["pass"] = cp.Password
		}
		server["users"] = []any{user}
	}
	outbound["settings"] = map[string]any{
		"servers": []any{server},
	}

	return outbound
}

// GetXrayTraffic fetches the current traffic statistics from the running Xray process.
func (s *XrayService) GetXrayTraffic() ([]*xray.Traffic, []*xray.ClientTraffic, error) {
	if !s.IsXrayRunning() {
		err := errors.New("xray is not running")
		logger.Debug("Attempted to fetch Xray traffic, but Xray is not running:", err)
		return nil, nil, err
	}
	apiPort := p.GetAPIPort()
	s.xrayAPI.Init(apiPort)
	defer s.xrayAPI.Close()

	traffic, clientTraffic, err := s.xrayAPI.GetTraffic(true)
	if err != nil {
		logger.Debug("Failed to fetch Xray traffic:", err)
		return nil, nil, err
	}
	return traffic, clientTraffic, nil
}

// RestartXray restarts the Xray process, optionally forcing a restart even if config unchanged.
func (s *XrayService) RestartXray(isForce bool) error {
	lock.Lock()
	defer lock.Unlock()
	logger.Debug("restart Xray, force:", isForce)
	isManuallyStopped.Store(false)

	xrayConfig, err := s.GetXrayConfig()
	if err != nil {
		return err
	}

	if s.IsXrayRunning() {
		if !isForce && p.GetConfig().Equals(xrayConfig) && !isNeedXrayRestart.Load() {
			logger.Debug("It does not need to restart Xray")
			return nil
		}
		p.Stop()
	}

	p = xray.NewProcess(xrayConfig)
	result = ""
	err = p.Start()
	if err != nil {
		return err
	}

	return nil
}

// StopXray stops the running Xray process.
func (s *XrayService) StopXray() error {
	lock.Lock()
	defer lock.Unlock()
	isManuallyStopped.Store(true)
	logger.Debug("Attempting to stop Xray...")
	if s.IsXrayRunning() {
		return p.Stop()
	}
	return errors.New("xray is not running")
}

// SetToNeedRestart marks that Xray needs to be restarted.
func (s *XrayService) SetToNeedRestart() {
	isNeedXrayRestart.Store(true)
}

// IsNeedRestartAndSetFalse checks if restart is needed and resets the flag to false.
func (s *XrayService) IsNeedRestartAndSetFalse() bool {
	return isNeedXrayRestart.CompareAndSwap(true, false)
}

// DidXrayCrash checks if Xray crashed by verifying it's not running and wasn't manually stopped.
func (s *XrayService) DidXrayCrash() bool {
	return !s.IsXrayRunning() && !isManuallyStopped.Load()
}

// buildBtAllowRouting 在 routing 配置里插入 BT 白名单规则：
// allowBt=true 的客户端，其 bittorrent 流量直连放行（跳过全局 bittorrent→blocked）。
// 白名单规则插到第一条 bittorrent 规则之前；找不到 bittorrent 规则则追加到末尾。
func buildBtAllowRouting(routingRaw json_util.RawMessage, outboundsRaw json_util.RawMessage, btAllowEmails []string) json_util.RawMessage {
	// 找 freedom 出站的 tag 作为放行出口，默认 "direct"
	freedomTag := "direct"
	var outbounds []any
	if err := json.Unmarshal([]byte(outboundsRaw), &outbounds); err == nil {
		for _, o := range outbounds {
			if om, ok := o.(map[string]any); ok && om["protocol"] == "freedom" {
				if t, ok2 := om["tag"].(string); ok2 && t != "" {
					freedomTag = t
					break
				}
			}
		}
	}

	allowRule := map[string]any{
		"type":        "field",
		"user":        btAllowEmails,
		"protocol":    []string{"bittorrent"},
		"outboundTag": freedomTag,
	}

	var routing map[string]any
	if err := json.Unmarshal([]byte(routingRaw), &routing); err != nil {
		return routingRaw
	}
	rules, _ := routing["rules"].([]any)
	// 插到第一条 bittorrent 规则之前，保证白名单先生效；找不到则放末尾
	insertIdx := len(rules)
	for i, r := range rules {
		rm, ok := r.(map[string]any)
		if !ok {
			continue
		}
		protos, _ := rm["protocol"].([]any)
		isBt := false
		for _, p := range protos {
			if ps, ok2 := p.(string); ok2 && ps == "bittorrent" {
				isBt = true
				break
			}
		}
		if isBt {
			insertIdx = i
			break
		}
	}
	rules = append(rules[:insertIdx], append([]any{allowRule}, rules[insertIdx:]...)...)
	routing["rules"] = rules
	newRouting, err := json.Marshal(routing)
	if err != nil {
		return routingRaw
	}
	return json_util.RawMessage(string(newRouting))
}
