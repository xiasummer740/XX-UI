package service

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/XiaSummer740/XX-UI/database"
	"github.com/XiaSummer740/XX-UI/database/model"
	"github.com/XiaSummer740/XX-UI/logger"
	"github.com/quic-go/quic-go"
)

// 节点真实可用性探测。
//
// 「延迟」如果只是浏览器到面板的 RTT，所有节点都一样，看不出节点好坏。
// 这里在服务端真起一个临时 xray 客户端，用该入站自己的配置连上去，
// 真拉一次 generate_204：拿到 204 才算「这个节点给谁都能用」。

const (
	nodeProbeStateKey = "nodeProbeState"
	// 同一节点两次实测的最小间隔
	nodeProbeInterval = 10 * time.Minute
)

// NodeProbeResult 是单个节点的一次实测结果。
type NodeProbeResult struct {
	OK         bool   `json:"ok"`
	DelayMs    int64  `json:"delayMs"`
	StatusCode int    `json:"statusCode"`
	Error      string `json:"error,omitempty"`
	Address    string `json:"address,omitempty"`
	At         int64  `json:"at"`
	// Kind 区分探测类型："tcp"=真实代理出站探测，"udp"=QUIC 端口级握手（hysteria 等 UDP 协议）
	Kind string `json:"kind,omitempty"`
}

func (s *InboundService) loadNodeProbeState() map[int]NodeProbeResult {
	state := map[int]NodeProbeResult{}
	var ss SettingService
	raw, err := ss.getString(nodeProbeStateKey)
	if err != nil || raw == "" {
		return state
	}
	_ = json.Unmarshal([]byte(raw), &state)
	if state == nil {
		state = map[int]NodeProbeResult{}
	}
	return state
}

func (s *InboundService) saveNodeProbeState(state map[int]NodeProbeResult) {
	bs, err := json.Marshal(state)
	if err != nil {
		return
	}
	var ss SettingService
	_ = ss.setString(nodeProbeStateKey, string(bs))
}

// NodeProbeSnapshot 供面板读取。
func (s *InboundService) NodeProbeSnapshot() map[int]NodeProbeResult {
	return s.loadNodeProbeState()
}

// probeAddress 选一个尽量贴近真实用户的连接地址：
// 有公网 IPv4 就用公网 IP（顺便验证防火墙/监听），否则退回 127.0.0.1。
func probeAddress(port int) string {
	addrs, err := net.InterfaceAddrs()
	if err == nil {
		for _, a := range addrs {
			if ipnet, ok := a.(*net.IPNet); ok && !ipnet.IP.IsLoopback() {
				if v4 := ipnet.IP.To4(); v4 != nil && !v4.IsPrivate() {
					return fmt.Sprintf("%s:%d", v4.String(), port)
				}
			}
		}
	}
	return fmt.Sprintf("127.0.0.1:%d", port)
}

// buildProbeOutbound 把一个入站转成指向它自己的客户端出站配置。
func buildProbeOutbound(ib *model.Inbound, address string, port int) (string, error) {
	host := address
	stream := map[string]any{}
	if strings.TrimSpace(ib.StreamSettings) != "" {
		if err := json.Unmarshal([]byte(ib.StreamSettings), &stream); err != nil {
			return "", fmt.Errorf("解析 streamSettings 失败: %v", err)
		}
	}
	// 客户端侧不需要 privateKey，需要由它推导出的 publicKey
	if rs, ok := stream["realitySettings"].(map[string]any); ok {
		privateKey, _ := rs["privateKey"].(string)
		if privateKey == "" {
			if settings, ok2 := rs["settings"].(map[string]any); ok2 {
				privateKey, _ = settings["privateKey"].(string)
			}
		}
		pub, err := derivePublicKey(privateKey)
		if err != nil {
			return "", err
		}
		clientRS := map[string]any{"publicKey": pub, "fingerprint": "chrome"}
		if names, ok2 := rs["serverNames"].([]any); ok2 && len(names) > 0 {
			clientRS["serverName"] = names[0]
		}
		if ids, ok2 := rs["shortIds"].([]any); ok2 && len(ids) > 0 {
			clientRS["shortId"] = ids[0]
		}
		stream = map[string]any{"network": stream["network"], "security": "reality", "realitySettings": clientRS}
		if stream["network"] == nil {
			stream["network"] = "tcp"
		}
	}

	var clients []map[string]any
	settings := map[string]any{}
	if strings.TrimSpace(ib.Settings) != "" {
		if err := json.Unmarshal([]byte(ib.Settings), &settings); err != nil {
			return "", fmt.Errorf("解析 settings 失败: %v", err)
		}
	}
	if arr, ok := settings["clients"].([]any); ok {
		for _, it := range arr {
			if m, ok2 := it.(map[string]any); ok2 {
				if enabled, has := m["enable"].(bool); has && !enabled {
					continue
				}
				clients = append(clients, m)
			}
		}
	}
	if len(clients) == 0 {
		return "", fmt.Errorf("没有可用客户端")
	}
	c := clients[0]

	outbound := map[string]any{
		"tag":            fmt.Sprintf("probe-%d", ib.Id),
		"protocol":       string(ib.Protocol),
		"streamSettings": stream,
	}

	switch string(ib.Protocol) {
	case "vless":
		user := map[string]any{"id": c["id"], "encryption": "none"}
		if flow, ok := c["flow"].(string); ok && flow != "" {
			user["flow"] = flow
		}
		outbound["settings"] = map[string]any{
			"vnext": []any{map[string]any{
				"address": host, "port": port, "users": []any{user},
			}},
		}
	case "vmess":
		outbound["settings"] = map[string]any{
			"vnext": []any{map[string]any{
				"address": host, "port": port,
				"users": []any{map[string]any{"id": c["id"], "security": "auto"}},
			}},
		}
	case "trojan":
		outbound["settings"] = map[string]any{
			"servers": []any{map[string]any{
				"address": host, "port": port, "password": c["password"],
			}},
		}
	case "shadowsocks":
		outbound["settings"] = map[string]any{
			"servers": []any{map[string]any{
				"address": host, "port": port,
				"method": settings["method"], "password": settings["password"],
			}},
		}
	default:
		return "", fmt.Errorf("暂不支持 %s 协议的真实探测", ib.Protocol)
	}

	bs, err := json.Marshal(outbound)
	if err != nil {
		return "", err
	}
	return string(bs), nil
}

// probeInboundUsability 对单个入站做一次真实代理测试。
func (s *InboundService) probeInboundUsability(ib *model.Inbound) NodeProbeResult {
	res := NodeProbeResult{At: time.Now().Unix()}
	addr := probeAddress(ib.Port)
	res.Address = addr
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		res.Error = err.Error()
		return res
	}
	var port int
	fmt.Sscanf(portStr, "%d", &port)

	// hysteria/hysteria2 是纯 UDP 协议，xray 没有对应出站，走不了 TestOutbound；
	// 改用 quic-go 直连做端口级握手，能验证「UDP 端口 + TLS 层」是否可达。
	if model.IsHysteria(ib.Protocol) {
		return s.probeHysteriaUsability(ib, host, port)
	}

	outboundJSON, err := buildProbeOutbound(ib, host, port)
	if err != nil {
		res.Error = err.Error()
		return res
	}
	var os OutboundService
	r, err := os.TestOutbound(outboundJSON, "https://www.gstatic.com/generate_204", "")
	if err != nil {
		res.Error = err.Error()
		return res
	}
	res.DelayMs = r.Delay
	res.StatusCode = r.StatusCode
	res.Error = r.Error
	res.OK = r.Success && r.StatusCode == 204
	// 面板里有人在测出站时会占用信号量，这不是节点故障，跳过本轮
	if !res.OK && strings.Contains(r.Error, "already running") {
		res.At = 0
	}
	if !res.OK && res.Error == "" {
		res.Error = fmt.Sprintf("HTTP %d", r.StatusCode)
	}
	return res
}

// nodeProbeMu 保护「读状态 → 逐条探测 → 写回」这一整段。
// 没有它时，cron 那一轮与「刚编辑完入站触发的补探」会同时跑：
// 两轮各自拿一份旧状态、各自写回，后写的那份把另一轮的结果整体覆盖，
// 表现就是「探测结果随机丢一半」。
var nodeProbeMu sync.Mutex

// RunNodeProbes 逐个节点做真实可用性实测。
// force=true 时跳过 10 分钟节流——入站刚被编辑过，旧结果已经没有意义。
func (s *InboundService) RunNodeProbes(force bool) {
	// 上一轮还没跑完就直接放弃这一轮：探测是幂等的，等下一轮即可，
	// 排队只会把线程池占满，还对 UI 无任何帮助。
	if !nodeProbeMu.TryLock() {
		logger.Debug("[nodeprobe] 上一轮探测未结束，跳过本轮")
		return
	}
	defer nodeProbeMu.Unlock()

	var inbounds []*model.Inbound
	if err := database.GetDB().Model(model.Inbound{}).Find(&inbounds).Error; err != nil {
		return
	}
	state := s.loadNodeProbeState()
	now := time.Now().Unix()
	changed := false

	for _, ib := range inbounds {
		if !ib.Enable {
			continue
		}
		if !force {
			if prev, ok := state[ib.Id]; ok && now-prev.At < int64(nodeProbeInterval.Seconds()) {
				continue
			}
		}
		res := s.probeInboundUsability(ib)
		if res.At == 0 {
			// 被面板里的出站测试占用，保留上一轮结果
			continue
		}
		state[ib.Id] = res
		changed = true
	}

	alive := map[int]bool{}
	for _, ib := range inbounds {
		alive[ib.Id] = true
	}
	for id := range state {
		if !alive[id] {
			delete(state, id)
			changed = true
		}
	}
	if changed {
		s.saveNodeProbeState(state)
	}
}

// probeHysteriaUsability 用 quic-go 直接向 hysteria 端口做一次 QUIC/TLS 握手。
// 握手成功仅代表「UDP 端口 + TLS 层可达」，不验证 hysteria 认证、不代表「能上网」，
// 故 Kind 标记为 udp、StatusCode 置 0，由前端展示为「UDP 可达」而非「可上网」。
//
// 分三档结果：
//   - 端口未绑定 → OK=false（真不可用）
//   - 端口已绑定 + QUIC 握手成功 → OK=true, Kind="udp"（UDP 可达，端口级）
//   - 端口已绑定 + 握手失败 → OK=true, Kind="udp-bound"（端口级已监听，握手因混淆/防火墙未验证）
func (s *InboundService) probeHysteriaUsability(ib *model.Inbound, host string, port int) NodeProbeResult {
	res := NodeProbeResult{
		At:      time.Now().Unix(),
		Address: net.JoinHostPort(host, strconv.Itoa(port)),
		Kind:    "udp",
	}
	// hysteria 是纯 UDP 协议，无 TCP 监听。先看本机进程是否真的绑定了该 UDP 端口：
	// 没绑定才是真「不可用」；绑定了则至少「端口级已监听」，不给假红告警。
	if !udpPortBound(port) {
		res.Error = "端口未监听"
		return res
	}
	sni := hysteriaProbeSNI(ib)
	tlsCfg := &tls.Config{
		NextProtos:         []string{"h3"},
		InsecureSkipVerify: true, // 本机自探测只关心端口/握手是否可达，不校验证书链
		ServerName:         sni,
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	start := time.Now()
	// 用回环地址握手，绕开公网 hairpin NAT / 防火墙，纯测本机 hysteria 服务。
	// 注意：入站若配置了 salamander 混淆，服务端会对每个 UDP 包先去混淆，
	// 裸 QUIC 握手包会被丢弃 → 这里超时。此时降级为「端口级已监听」。
	conn, err := quic.DialAddr(ctx, net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), tlsCfg, &quic.Config{
		HandshakeIdleTimeout: 4 * time.Second,
		MaxIdleTimeout:       5 * time.Second,
	})
	if err != nil {
		res.OK = true
		res.Kind = "udp-bound"
		res.DelayMs = 0
		res.Error = ""
		return res
	}
	_ = conn.CloseWithError(0, "")
	res.DelayMs = time.Since(start).Milliseconds()
	res.OK = true
	return res
}

// hysteriaProbeSNI 取 hysteria 入站的 TLS SNI：
// 优先用配置的 serverName；否则从配置的证书文件解析第一个 DNS SAN / CN。
// 都拿不到返回空（InsecureSkipVerify 下仍可握手，只是不带 SNI）。
func hysteriaProbeSNI(ib *model.Inbound) string {
	stream := map[string]any{}
	if strings.TrimSpace(ib.StreamSettings) != "" {
		_ = json.Unmarshal([]byte(ib.StreamSettings), &stream)
	}
	if tlsRaw, ok := stream["tlsSettings"].(map[string]any); ok {
		if sn, ok2 := tlsRaw["serverName"].(string); ok2 && strings.TrimSpace(sn) != "" {
			return strings.TrimSpace(sn)
		}
		if certs, ok2 := tlsRaw["certificates"].([]any); ok2 && len(certs) > 0 {
			if c0, ok3 := certs[0].(map[string]any); ok3 {
				if cf, ok4 := c0["certificateFile"].(string); ok4 && strings.TrimSpace(cf) != "" {
					if san := certFileSAN(strings.TrimSpace(cf)); san != "" {
						return san
					}
				}
			}
		}
	}
	return ""
}

// certFileSAN 从 PEM 证书文件解析第一个可用于 SNI 的域名（优先 DNS SAN，其次 CN）。
func certFileSAN(path string) string {
	bs, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	block, _ := pem.Decode(bs)
	if block == nil {
		return ""
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return ""
	}
	if len(cert.DNSNames) > 0 {
		return cert.DNSNames[0]
	}
	return cert.Subject.CommonName
}
