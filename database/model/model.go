// Package model defines the database models and data structures used by the XX-UI panel.
package model

import (
	"fmt"
	"time"

	"github.com/XiaSummer740/XX-UI/util/json_util"
	"github.com/XiaSummer740/XX-UI/xray"
)

// Protocol represents the protocol type for Xray inbounds.
type Protocol string

// Protocol constants for different Xray inbound protocols
const (
	VMESS       Protocol = "vmess"
	VLESS       Protocol = "vless"
	Tunnel      Protocol = "tunnel"
	HTTP        Protocol = "http"
	Trojan      Protocol = "trojan"
	Shadowsocks Protocol = "shadowsocks"
	Mixed       Protocol = "mixed"
	WireGuard   Protocol = "wireguard"
	// UI stores Hysteria v1 and v2 both as "hysteria" and uses
	// settings.version to discriminate. Imports from outside the panel
	// can carry the literal "hysteria2" string, so IsHysteria below
	// accepts both.
	Hysteria  Protocol = "hysteria"
	Hysteria2 Protocol = "hysteria2"
)

// IsHysteria returns true for both "hysteria" and "hysteria2".
// Use instead of a bare ==model.Hysteria check: a v2 inbound stored
// with the literal v2 string would otherwise fall through (#4081).
func IsHysteria(p Protocol) bool {
	return p == Hysteria || p == Hysteria2
}

// User represents a user account in the XX-UI panel.
type User struct {
	Id       int    `json:"id" gorm:"primaryKey;autoIncrement"`
	Username string `json:"username"`
	Password string `json:"password"`
}

// Inbound represents an Xray inbound configuration with traffic statistics and settings.
type Inbound struct {
	Id                   int                  `json:"id" form:"id" gorm:"primaryKey;autoIncrement"`                                                    // Unique identifier
	UserId               int                  `json:"-"`                                                                                               // Associated user ID
	Up                   int64                `json:"up" form:"up"`                                                                                    // Upload traffic in bytes
	Down                 int64                `json:"down" form:"down"`                                                                                // Download traffic in bytes
	Total                int64                `json:"total" form:"total"`                                                                              // Total traffic limit in bytes
	AllTime              int64                `json:"allTime" form:"allTime" gorm:"default:0"`                                                         // All-time traffic usage
	Remark               string               `json:"remark" form:"remark"`                                                                            // Human-readable remark
	Enable               bool                 `json:"enable" form:"enable" gorm:"index:idx_enable_traffic_reset,priority:1"`                           // Whether the inbound is enabled
	ExpiryTime           int64                `json:"expiryTime" form:"expiryTime"`                                                                    // Expiration timestamp
	TrafficReset         string               `json:"trafficReset" form:"trafficReset" gorm:"default:never;index:idx_enable_traffic_reset,priority:2"` // Traffic reset schedule
	LastTrafficResetTime int64                `json:"lastTrafficResetTime" form:"lastTrafficResetTime" gorm:"default:0"`                               // Last traffic reset timestamp
	ResetDay             int                  `json:"resetDay" form:"resetDay" gorm:"default:1"`                                                       // Custom reset day of month (1-31) for "custom_date" mode
	ClientStats          []xray.ClientTraffic `gorm:"foreignKey:InboundId;references:Id" json:"clientStats" form:"clientStats"`                        // Client traffic statistics

	// ChainProxy stores upstream proxy config for chain proxying via streamSettings.sockopt.dialerProxy
	// Format: {"protocol":"socks","address":"127.0.0.1","port":1080,"user":"","password":""}
	ChainProxy string `json:"chainProxy" form:"chainProxy" gorm:"default:''"`

	// EnableChainProxy controls whether the chain proxy is active.
	// When false, the chain proxy config is preserved but not applied to xray config.
	EnableChainProxy bool `json:"enableChainProxy" form:"enableChainProxy" gorm:"default:false"`

	// DeviceLimit limits the number of unique client IPs that can connect to this inbound.
	// 0 means no limit.
	DeviceLimit int `json:"deviceLimit" form:"deviceLimit" gorm:"default:0;column:device_limit"`

	// AllowRemote controls whether this inbound can be managed via remote API.
	AllowRemote bool `json:"allowRemote" form:"allowRemote" gorm:"default:false;column:allow_remote"`

	// Xray configuration fields
	Listen         string   `json:"listen" form:"listen"`
	Port           int      `json:"port" form:"port"`
	Protocol       Protocol `json:"protocol" form:"protocol"`
	Settings       string   `json:"settings" form:"settings"`
	StreamSettings string   `json:"streamSettings" form:"streamSettings"`
	Tag            string   `json:"tag" form:"tag" gorm:"unique"`
	Sniffing       string   `json:"sniffing" form:"sniffing"`
}

// OutboundTraffics tracks traffic statistics for Xray outbound connections.
type OutboundTraffics struct {
	Id    int    `json:"id" form:"id" gorm:"primaryKey;autoIncrement"`
	Tag   string `json:"tag" form:"tag" gorm:"unique"`
	Up    int64  `json:"up" form:"up" gorm:"default:0"`
	Down  int64  `json:"down" form:"down" gorm:"default:0"`
	Total int64  `json:"total" form:"total" gorm:"default:0"`
}

// InboundClientIps stores IP addresses associated with inbound clients for access control.
type InboundClientIps struct {
	Id          int    `json:"id" gorm:"primaryKey;autoIncrement"`
	ClientEmail string `json:"clientEmail" form:"clientEmail" gorm:"unique"`
	Ips         string `json:"ips" form:"ips"`
}

// HistoryOfSeeders tracks which database seeders have been executed to prevent re-running.
type HistoryOfSeeders struct {
	Id         int    `json:"id" gorm:"primaryKey;autoIncrement"`
	SeederName string `json:"seederName"`
}

// TrafficHistory 保存每次流量重置前的当期用量快照。
// 重置本身会把 up/down 归零，不落快照就无法回答「某个月用了多少」。
// Email 为空字符串的那条记录代表该入站的合计（客户端之和可能小于入站统计）。
type TrafficHistory struct {
	Id          int    `json:"id" gorm:"primaryKey;autoIncrement"`
	InboundId   int    `json:"inboundId" gorm:"index:idx_th_inbound;uniqueIndex:idx_th_unique,priority:1"`
	Email       string `json:"email" gorm:"index:idx_th_email;uniqueIndex:idx_th_unique,priority:2"`
	PeriodStart int64  `json:"periodStart"`                                                                   // 上期重置时间(ms)，0 表示首次
	PeriodEnd   int64  `json:"periodEnd" gorm:"uniqueIndex:idx_th_unique,priority:3;index:idx_th_period_end"` // 本期重置时间(ms)
	Up          int64  `json:"up"`
	Down        int64  `json:"down"`
	Reason      string `json:"reason"` // 触发原因: custom_date / monthly / manual ...
	CreatedAt   int64  `json:"createdAt"`
}

// ClientTrafficHourly 按小时桶累计每个客户端的流量增量，用来回答「最近 24 小时用了多少」。
// client_traffics 只存累计总量（一重置就归零），TrafficHistory 只在重置那一刻落快照，
// 两者都算不出滑动窗口用量，所以单独按小时累加。
type ClientTrafficHourly struct {
	Id        int    `json:"id" gorm:"primaryKey;autoIncrement"`
	Email     string `json:"email" gorm:"uniqueIndex:idx_cth_email_hour,priority:1"`
	HourStart int64  `json:"hourStart" gorm:"uniqueIndex:idx_cth_email_hour,priority:2;index:idx_cth_hour"`
	Up        int64  `json:"up"`
	Down      int64  `json:"down"`
}

// GenXrayInboundConfig generates an Xray inbound configuration from the Inbound model.
func (i *Inbound) GenXrayInboundConfig() *xray.InboundConfig {
	listen := i.Listen
	// Default to 0.0.0.0 (all interfaces) when listen is empty
	// This ensures proper dual-stack IPv4/IPv6 binding in systems where bindv6only=0
	if listen == "" {
		listen = "0.0.0.0"
	}
	listen = fmt.Sprintf("\"%v\"", listen)
	return &xray.InboundConfig{
		Listen:         json_util.RawMessage(listen),
		Port:           i.Port,
		Protocol:       string(i.Protocol),
		Settings:       json_util.RawMessage(i.Settings),
		StreamSettings: json_util.RawMessage(i.StreamSettings),
		Tag:            i.Tag,
		Sniffing:       json_util.RawMessage(i.Sniffing),
	}
}

// Setting stores key-value configuration settings for the XX-UI panel.
type Setting struct {
	Id    int    `json:"id" form:"id" gorm:"primaryKey;autoIncrement"`
	Key   string `json:"key" form:"key"`
	Value string `json:"value" form:"value"`
}

type CustomGeoResource struct {
	Id            int    `json:"id" gorm:"primaryKey;autoIncrement"`
	Type          string `json:"type" gorm:"not null;uniqueIndex:idx_custom_geo_type_alias;column:geo_type"`
	Alias         string `json:"alias" gorm:"not null;uniqueIndex:idx_custom_geo_type_alias"`
	Url           string `json:"url" gorm:"not null"`
	LocalPath     string `json:"localPath" gorm:"column:local_path"`
	LastUpdatedAt int64  `json:"lastUpdatedAt" gorm:"default:0;column:last_updated_at"`
	LastModified  string `json:"lastModified" gorm:"column:last_modified"`
	CreatedAt     int64  `json:"createdAt" gorm:"autoCreateTime;column:created_at"`
	UpdatedAt     int64  `json:"updatedAt" gorm:"autoUpdateTime;column:updated_at"`
}

// Client represents a client configuration for Xray inbounds with traffic limits and settings.
type Client struct {
	ID       string `json:"id,omitempty"`       // Unique client identifier
	Security string `json:"security"`           // Security method (e.g., "auto", "aes-128-gcm")
	Password string `json:"password,omitempty"` // Client password

	// SpeedLimit 限制该用户的最大上传/下载速度，单位 KB/s，0 表示不限速
	SpeedLimit int `json:"speedLimit" form:"speedLimit"`
	// AllowBt 允许该客户端使用 BT 流量。true = 跳过全局 bittorrent 屏蔽，走直连出站；false/缺省 = 受全局 BT 屏蔽约束
	AllowBt bool `json:"allowBt" form:"allowBt"`

	Flow       string `json:"flow,omitempty"`               // Flow control (XTLS)
	Auth       string `json:"auth,omitempty"`               // Auth password (Hysteria)
	Email      string `json:"email"`                        // Client email identifier
	LimitIP    int    `json:"limitIp"`                      // IP limit for this client
	TotalGB    int64  `json:"totalGB" form:"totalGB"`       // Total traffic limit in GB
	ExpiryTime int64  `json:"expiryTime" form:"expiryTime"` // Expiration timestamp
	Enable     bool   `json:"enable" form:"enable"`         // Whether the client is enabled
	TgID       int64  `json:"tgId" form:"tgId"`             // Telegram user ID for notifications
	SubID      string `json:"subId" form:"subId"`           // Subscription identifier
	// PrevSubIDs 保存该客户端用过的历史订阅 ID。改订阅 ID 后，
	// 老链接 .../sub/<旧ID> 依旧能命中同一个客户端，已经发出去的订阅不会失效。
	PrevSubIDs []string `json:"prevSubIds,omitempty" form:"prevSubIds"` // Historical subscription identifiers
	Comment    string   `json:"comment" form:"comment"`                 // Client comment
	Reset      int      `json:"reset" form:"reset"`                     // Reset period in days
	CreatedAt  int64    `json:"created_at,omitempty"`                   // Creation timestamp
	UpdatedAt  int64    `json:"updated_at,omitempty"`                   // Last update timestamp
}

// RemoteServer represents a remote panel server for multi-server management.
// Type 0 = 被控端 VPS (remote panel), Type 1 = 中转机 VPS (relay/transit node).
type RemoteServer struct {
	Id        int       `json:"id" form:"id" gorm:"primaryKey;autoIncrement"`
	Name      string    `json:"name" form:"name"`         // Display name / remark
	URL       string    `json:"url" form:"url"`           // Panel URL (e.g., http://ip:port)
	Username  string    `json:"username" form:"username"` // Login username
	Password  string    `json:"password" form:"password"` // Login password
	Type      int       `json:"type" form:"type"`         // 0 = controlled VPS, 1 = transit VPS
	LastLink  string    `json:"lastLink" form:"lastLink"` // Last deployment link for transit VPS
	CreatedAt time.Time `json:"createdAt" form:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt" form:"updatedAt"`
}

// Order 是流量商店的订单：买家在 Telegram 下单，管理员确认到账后自动开通。
type Order struct {
	Id          int     `json:"id" form:"id" gorm:"primaryKey;autoIncrement"`
	ChatId      int64   `json:"chatId" form:"chatId" gorm:"index"` // 买家 Telegram 用户 ID
	TgName      string  `json:"tgName" form:"tgName"`              // 买家昵称（方便人工核对）
	PlanGb      int     `json:"planGb" form:"planGb"`              // 购买的流量（GB）
	Cycle       string  `json:"cycle" form:"cycle"`                // month / quarter / year
	Days        int     `json:"days" form:"days"`                  // 有效期天数
	Price       float64 `json:"price" form:"price"`                // 成交价（元）
	Status      string  `json:"status" form:"status" gorm:"index"` // pending / approved / rejected
	ClientEmail string  `json:"clientEmail" form:"clientEmail"`    // 开通后生成的客户端 email
	Remark      string  `json:"remark" form:"remark"`              // 备注（拒绝原因等）
	CreatedAt   int64   `json:"createdAt" form:"createdAt"`
	HandledAt   int64   `json:"handledAt" form:"handledAt"`
	HandledBy   int64   `json:"handledBy" form:"handledBy"`    // 处理该订单的管理员
	Aoid        string  `json:"aoid" form:"aoid" gorm:"index"` // BufPay 订单号，用于主动查单对账
	// LineCount 是开通这一单时使用的线路数（下单那一刻投放入站的个数）。
	// 撤销要按「当时均分的基数」扣回，而不是按撤销时用户还有几条线路——
	// 管理员后来加/减了投放线路，两者就不相等，扣多扣少都会算错账。
	LineCount int `json:"lineCount" form:"lineCount" gorm:"default:0"`
}

// ShopNotice 记录已经给买家发过的提醒（流量快用完 / 快到期），避免重复轰炸。
type ShopNotice struct {
	Id     int    `json:"id" form:"id" gorm:"primaryKey;autoIncrement"`
	Email  string `json:"email" form:"email" gorm:"index"` // 客户端 email（tg<用户ID>）
	Kind   string `json:"kind" form:"kind"`                // usage80 / usage100 / expiring / expired
	SentAt int64  `json:"sentAt" form:"sentAt"`
}

// LatencySample 是三网延迟监测的一轮探测结果：
// 每个「城市 × 运营商」每轮存一行，保留 30 天（由清理逻辑裁剪）。
// 用来自检「这条线路对国内哪个城市/哪家运营商好」，
// 延迟大小、丢包、抖动都能看出来。
type LatencySample struct {
	Id     int    `json:"id" gorm:"primaryKey;autoIncrement"`
	City   string `json:"city" gorm:"index:idx_lat_cell_ts,priority:1"`                // 深圳 / 北京 / 上海 / 成都
	Isp    string `json:"isp" gorm:"index:idx_lat_cell_ts,priority:2"`                 // 电信 / 联通 / 移动
	Target string `json:"target"`                                                      // 实际探测到的测点 IP
	Ts     int64  `json:"ts" gorm:"index:idx_lat_cell_ts,priority:3;index:idx_lat_ts"` // unix 秒
	// 单独的 ts 索引：汇总查询只按时间过滤（WHERE ts >= ?），没有它就得全表扫 30 万行
	Sent    int     `json:"sent"`    // 发出的包数
	Recv    int     `json:"recv"`    // 收到的包数
	LossPct float64 `json:"lossPct"` // 丢包率 %
	MinMs   float64 `json:"minMs"`
	AvgMs   float64 `json:"avgMs"`
	MaxMs   float64 `json:"maxMs"`
	Jitter  float64 `json:"jitter"` // mdev，抖动
	// Mode 探测方式：icmp（默认；老数据为空也按 icmp 处理）/ tcp（TCP 握手）
	Mode string `json:"mode" gorm:"index:idx_lat_mode"`
	// 同一轮顺带测到的 TCP 握手数据（ICMP 与 TCP 同频采样，前端按模式切视图）
	TcpTarget  string  `json:"tcpTarget"`
	TcpSent    int     `json:"tcpSent"`
	TcpRecv    int     `json:"tcpRecv"`
	TcpLossPct float64 `json:"tcpLossPct"`
	TcpMinMs   float64 `json:"tcpMinMs"`
	TcpAvgMs   float64 `json:"tcpAvgMs"`
	TcpMaxMs   float64 `json:"tcpMaxMs"`
}

// SysSample 是服务器自身的运行指标采样（每 30 秒一行，保留 7 天）：
// CPU / 负载 / 内存 / Swap / 磁盘 / 网络速率 / 进程数 / TCP-UDP 连接数。
type SysSample struct {
	Id      int     `json:"id" gorm:"primaryKey;autoIncrement"`
	Ts      int64   `json:"ts" gorm:"index:idx_sys_ts"` // unix 秒
	Cpu     float64 `json:"cpu"`                        // CPU 使用率 %
	Load1   float64 `json:"load1"`
	Load5   float64 `json:"load5"`
	Load15  float64 `json:"load15"`
	MemPct  float64 `json:"memPct"`  // 内存使用率 %
	SwapPct float64 `json:"swapPct"` // Swap 使用率 %
	DiskPct float64 `json:"diskPct"` // 根分区使用率 %
	NetIn   float64 `json:"netIn"`   // 下行 B/s
	NetOut  float64 `json:"netOut"`  // 上行 B/s
	Procs   int     `json:"procs"`   // 进程数
	Tcp     int     `json:"tcp"`
	Udp     int     `json:"udp"`
}
