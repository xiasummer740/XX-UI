package service

import (
	"context"
	"net"
	"time"

	"github.com/XiaSummer740/XX-UI/database"
	"github.com/XiaSummer740/XX-UI/database/model"
)

// 面板自主诊断：全部在面板进程内完成，不依赖外部探针。
// 用途：家宽探针失联（silent）时，区分「中国方向被封锁」还是「本地问题 / 家宽掉线」。
//
//   - 本机端口监听：127.0.0.1 上该端口有没有进程在听 → 排除 xray 没起来
//   - 本机防火墙：ufw 是否 active 且未放行该端口 → 排除自己挡自己
//   - 家宽在线：VPS 反向 ping 探针最后上报的家宽公网 IP → 家宽掉线 vs 在线但上行不通
//   - VPS 出口：向国内公共 DNS 的 53 端口做 TCP 握手 → 排除 VPS 自身出网故障

// SelfCheckPort 单个端口的本机自检结果。
type SelfCheckPort struct {
	Port            int  `json:"port"`
	Listening       bool `json:"listening"`
	FirewallBlocked bool `json:"firewallBlocked"`
}

// SelfCheckEgress 一条 VPS → 国内目标的 TCP 出口探测。
type SelfCheckEgress struct {
	IP string `json:"ip"`
	OK bool   `json:"ok"`
	Ms int64  `json:"ms"`
}

// SelfCheckResult 是面板自主诊断的汇总。
type SelfCheckResult struct {
	Host         string            `json:"host"`
	Ports        []SelfCheckPort   `json:"ports"`
	HomeSrc      string            `json:"homeSrc"`
	HomeAlive    bool              `json:"homeAlive"`  // VPS ping 家宽公网 IP，通=家宽在线
	HomePingMs   float64           `json:"homePingMs"` // 家宽 ping 平均延迟
	HomePingLoss float64           `json:"homePingLoss"`
	EgressCN     []SelfCheckEgress `json:"egressCn"`
}

// RunSelfCheck 跑一次面板自主诊断。任何单项失败都不影响整体返回。
func RunSelfCheck() *SelfCheckResult {
	res := &SelfCheckResult{Host: publicIPv4()}

	seen := map[int]bool{}
	var inbounds []*model.Inbound
	if err := database.GetDB().Model(model.Inbound{}).
		Where("enable = ?", true).Order("id asc").Find(&inbounds).Error; err == nil {
		for _, ib := range inbounds {
			if ib.Port <= 0 || seen[ib.Port] {
				continue
			}
			seen[ib.Port] = true
			res.Ports = append(res.Ports, SelfCheckPort{
				Port:            ib.Port,
				Listening:       portListening(ib.Port, udpNeededForProtocol(string(ib.Protocol))),
				FirewallBlocked: portFirewallBlocked(ib.Port, udpNeededForProtocol(string(ib.Protocol))),
			})
		}
	}

	// 家宽反向探测：ping 探针最后一次上报的源 IP。
	if st := GetVPSProbeStatus(0); st != nil && st.Last != nil && st.Last.Src != "" {
		src := st.Last.Src
		res.HomeSrc = src
		if ip := net.ParseIP(src); ip != nil {
			r := (&LatencyService{}).PingOnce(context.Background(), src, 2)
			res.HomeAlive = r.Recv > 0
			res.HomePingMs = r.AvgMs
			res.HomePingLoss = r.LossPct
		}
	}

	// VPS 出口：国内公共 DNS 的 TCP 53 握手（阿里 / 腾讯 / 114）。
	for _, ip := range []string{"223.5.5.5", "119.29.29.29", "114.114.114.114"} {
		res.EgressCN = append(res.EgressCN, tcpDial53(ip))
	}
	return res
}

// portFirewallBlocked 判断某端口是否被本机防火墙拦截（ufw active 且未放行）。
// udpOnly 为 true（hysteria / tuic / wireguard）时查 udp 规则是否放行 ——
// 只查 tcp 会把放行了 UDP 的 hysteria 端口误判成「被防火墙挡住」。
func portFirewallBlocked(port int, udpOnly bool) bool {
	bin := ufwBinary()
	if bin == "" {
		return false
	}
	status, err := ufwStatus(bin)
	if err != nil || !ufwIsActive(status) {
		return false
	}
	proto := "tcp"
	if udpOnly {
		proto = "udp"
	}
	return !ufwPortAllowed(status, port, proto)
}

// tcpDial53 对目标做一次 TCP 53 握手探测。
func tcpDial53(ip string) SelfCheckEgress {
	e := SelfCheckEgress{IP: ip}
	start := time.Now()
	conn, err := net.DialTimeout("tcp", ip+":53", 2500*time.Millisecond)
	if err != nil {
		return e
	}
	_ = conn.Close()
	e.OK = true
	e.Ms = time.Since(start).Milliseconds()
	return e
}
