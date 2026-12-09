// Package entity defines data structures and entities used by the web layer of the XX-UI panel.
package entity

import (
	"crypto/tls"
	"math"
	"net"
	"strings"
	"time"

	"github.com/XiaSummer740/XX-UI/util/common"
)

// Msg represents a standard API response message with success status, message text, and optional data object.
type Msg struct {
	Success bool   `json:"success"` // Indicates if the operation was successful
	Msg     string `json:"msg"`     // Response message text
	Obj     any    `json:"obj"`     // Optional data object
}

// AllSetting contains all configuration settings for the XX-UI panel including web server, Telegram bot, and subscription settings.
type AllSetting struct {
	// Web server settings
	WebListen     string `json:"webListen" form:"webListen"`         // Web server listen IP address
	WebDomain     string `json:"webDomain" form:"webDomain"`         // Web server domain for domain validation
	WebPort       int    `json:"webPort" form:"webPort"`             // Web server port number
	WebCertFile   string `json:"webCertFile" form:"webCertFile"`     // Path to SSL certificate file for web server
	WebKeyFile    string `json:"webKeyFile" form:"webKeyFile"`       // Path to SSL private key file for web server
	WebBasePath   string `json:"webBasePath" form:"webBasePath"`     // Base path for web panel URLs
	SessionMaxAge int    `json:"sessionMaxAge" form:"sessionMaxAge"` // Session maximum age in minutes

	// UI settings
	PageSize    int    `json:"pageSize" form:"pageSize"`       // Number of items per page in lists
	ExpireDiff  int    `json:"expireDiff" form:"expireDiff"`   // Expiration warning threshold in days
	TrafficDiff int    `json:"trafficDiff" form:"trafficDiff"` // Traffic warning threshold percentage
	RemarkModel string `json:"remarkModel" form:"remarkModel"` // Remark model pattern for inbounds
	Datepicker  string `json:"datepicker" form:"datepicker"`   // Date picker format

	// Traffic reset defaults
	DefaultResetMethod string `json:"defaultResetMethod" form:"defaultResetMethod"` // Default traffic reset method for new inbounds (never/hourly/daily/weekly/monthly/custom_date)
	DefaultResetDay    int    `json:"defaultResetDay" form:"defaultResetDay"`       // Default reset day of month for "custom_date" mode (1-31)

	// Telegram bot settings
	TgBotEnable      bool   `json:"tgBotEnable" form:"tgBotEnable"`           // Enable Telegram bot notifications
	TgBotToken       string `json:"tgBotToken" form:"tgBotToken"`             // Telegram bot token
	TgBotProxy       string `json:"tgBotProxy" form:"tgBotProxy"`             // Proxy URL for Telegram bot
	TgBotAPIServer   string `json:"tgBotAPIServer" form:"tgBotAPIServer"`     // Custom API server for Telegram bot
	TgBotChatId      string `json:"tgBotChatId" form:"tgBotChatId"`           // Telegram chat ID for notifications
	TgRunTime        string `json:"tgRunTime" form:"tgRunTime"`               // Cron schedule for Telegram notifications
	TgBotBackup      bool   `json:"tgBotBackup" form:"tgBotBackup"`           // Enable database backup via Telegram
	TgBotLoginNotify bool   `json:"tgBotLoginNotify" form:"tgBotLoginNotify"` // Send login notifications
	TgCpu            int    `json:"tgCpu" form:"tgCpu"`                       // CPU usage threshold for alerts
	TgLang           string `json:"tgLang" form:"tgLang"`                     // Telegram bot language

	// Security settings
	TimeLocation    string `json:"timeLocation" form:"timeLocation"`       // Time zone location
	TwoFactorEnable bool   `json:"twoFactorEnable" form:"twoFactorEnable"` // Enable two-factor authentication
	TwoFactorToken  string `json:"twoFactorToken" form:"twoFactorToken"`   // Two-factor authentication token

	// Subscription server settings
	SubEnable                   bool   `json:"subEnable" form:"subEnable"`                                     // Enable subscription server
	SubJsonEnable               bool   `json:"subJsonEnable" form:"subJsonEnable"`                             // Enable JSON subscription endpoint
	SubTitle                    string `json:"subTitle" form:"subTitle"`                                       // Subscription title
	SubSupportUrl               string `json:"subSupportUrl" form:"subSupportUrl"`                             // Subscription support URL
	SubProfileUrl               string `json:"subProfileUrl" form:"subProfileUrl"`                             // Subscription profile URL
	SubAnnounce                 string `json:"subAnnounce" form:"subAnnounce"`                                 // Subscription announce
	SubEnableRouting            bool   `json:"subEnableRouting" form:"subEnableRouting"`                       // Enable routing for subscription
	SubRoutingRules             string `json:"subRoutingRules" form:"subRoutingRules"`                         // Subscription global routing rules (Only for Happ)
	SubListen                   string `json:"subListen" form:"subListen"`                                     // Subscription server listen IP
	SubPort                     int    `json:"subPort" form:"subPort"`                                         // Subscription server port
	SubPath                     string `json:"subPath" form:"subPath"`                                         // Base path for subscription URLs
	SubDomain                   string `json:"subDomain" form:"subDomain"`                                     // Domain for subscription server validation
	SubCertFile                 string `json:"subCertFile" form:"subCertFile"`                                 // SSL certificate file for subscription server
	SubKeyFile                  string `json:"subKeyFile" form:"subKeyFile"`                                   // SSL private key file for subscription server
	SubUpdates                  int    `json:"subUpdates" form:"subUpdates"`                                   // Subscription update interval in minutes
	ExternalTrafficInformEnable bool   `json:"externalTrafficInformEnable" form:"externalTrafficInformEnable"` // Enable external traffic reporting
	ExternalTrafficInformURI    string `json:"externalTrafficInformURI" form:"externalTrafficInformURI"`       // URI for external traffic reporting
	SubEncrypt                  bool   `json:"subEncrypt" form:"subEncrypt"`                                   // Encrypt subscription responses
	SubShowInfo                 bool   `json:"subShowInfo" form:"subShowInfo"`                                 // Show client information in subscriptions
	SubURI                      string `json:"subURI" form:"subURI"`                                           // Subscription server URI
	SubJsonPath                 string `json:"subJsonPath" form:"subJsonPath"`                                 // Path for JSON subscription endpoint
	SubJsonURI                  string `json:"subJsonURI" form:"subJsonURI"`                                   // JSON subscription server URI
	SubClashEnable              bool   `json:"subClashEnable" form:"subClashEnable"`                           // Enable Clash/Mihomo subscription endpoint
	SubClashPath                string `json:"subClashPath" form:"subClashPath"`                               // Path for Clash/Mihomo subscription endpoint
	SubClashURI                 string `json:"subClashURI" form:"subClashURI"`                                 // Clash/Mihomo subscription server URI
	SubJsonFragment             string `json:"subJsonFragment" form:"subJsonFragment"`                         // JSON subscription fragment configuration
	SubJsonNoises               string `json:"subJsonNoises" form:"subJsonNoises"`                             // JSON subscription noise configuration
	SubJsonMux                  string `json:"subJsonMux" form:"subJsonMux"`                                   // JSON subscription mux configuration
	SubJsonRules                string `json:"subJsonRules" form:"subJsonRules"`

	// LDAP settings
	LdapEnable     bool   `json:"ldapEnable" form:"ldapEnable"`
	LdapHost       string `json:"ldapHost" form:"ldapHost"`
	LdapPort       int    `json:"ldapPort" form:"ldapPort"`
	LdapUseTLS     bool   `json:"ldapUseTLS" form:"ldapUseTLS"`
	LdapBindDN     string `json:"ldapBindDN" form:"ldapBindDN"`
	LdapPassword   string `json:"ldapPassword" form:"ldapPassword"`
	LdapBaseDN     string `json:"ldapBaseDN" form:"ldapBaseDN"`
	LdapUserFilter string `json:"ldapUserFilter" form:"ldapUserFilter"`
	LdapUserAttr   string `json:"ldapUserAttr" form:"ldapUserAttr"` // e.g., mail or uid
	LdapVlessField string `json:"ldapVlessField" form:"ldapVlessField"`
	LdapSyncCron   string `json:"ldapSyncCron" form:"ldapSyncCron"`
	// Generic flag configuration
	LdapFlagField         string `json:"ldapFlagField" form:"ldapFlagField"`
	LdapTruthyValues      string `json:"ldapTruthyValues" form:"ldapTruthyValues"`
	LdapInvertFlag        bool   `json:"ldapInvertFlag" form:"ldapInvertFlag"`
	LdapInboundTags       string `json:"ldapInboundTags" form:"ldapInboundTags"`
	LdapAutoCreate        bool   `json:"ldapAutoCreate" form:"ldapAutoCreate"`
	LdapAutoDelete        bool   `json:"ldapAutoDelete" form:"ldapAutoDelete"`
	LdapDefaultTotalGB    int    `json:"ldapDefaultTotalGB" form:"ldapDefaultTotalGB"`
	LdapDefaultExpiryDays int    `json:"ldapDefaultExpiryDays" form:"ldapDefaultExpiryDays"`
	LdapDefaultLimitIP    int    `json:"ldapDefaultLimitIP" form:"ldapDefaultLimitIP"`

	// Database backup settings
	DbBackupEnable    bool   `json:"dbBackupEnable" form:"dbBackupEnable"`       // Enable automatic database backup
	DbBackupPath      string `json:"dbBackupPath" form:"dbBackupPath"`           // Backup directory path
	DbBackupRetention int    `json:"dbBackupRetention" form:"dbBackupRetention"` // Number of backups to retain

	// Xray periodic restart settings
	XrayRestartEnable bool   `json:"xrayRestartEnable" form:"xrayRestartEnable"` // Enable periodic xray restart
	XrayRestartCron   string `json:"xrayRestartCron" form:"xrayRestartCron"`     // Cron expression for xray restart schedule

	// URI randomization settings
	UriRandomizeEnable bool `json:"uriRandomizeEnable" form:"uriRandomizeEnable"` // Enable panel URI path randomization on startup

	// Remote API access
	ApiKey string `json:"apiKey" form:"apiKey"`

	// VPS information settings
	VpsName          string `json:"vpsName" form:"vpsName"`                   // VPS name/label
	VpsIP            string `json:"vpsIP" form:"vpsIP"`                       // VPS IP address
	VpsLocation      string `json:"vpsLocation" form:"vpsLocation"`           // VPS location/datacenter
	VpsSpecs         string `json:"vpsSpecs" form:"vpsSpecs"`                 // VPS specifications (CPU/RAM/disk)
	VpsPurchaseDate  string `json:"vpsPurchaseDate" form:"vpsPurchaseDate"`   // VPS purchase date (Unix timestamp)
	VpsNodeInfo      string `json:"vpsNodeInfo" form:"vpsNodeInfo"`           // VPS node info for inbound auto-fill
	VpsNotes         string `json:"vpsNotes" form:"vpsNotes"`                 // VPS notes
	VpsResetDay      int    `json:"vpsResetDay" form:"vpsResetDay"`           // VPS traffic reset day of month (1-31)
	VpsQuotaGB       int    `json:"vpsQuotaGB" form:"vpsQuotaGB"`             // VPS 套餐总流量（GB），0 表示未配置
	VpsQuotaNotify   string `json:"vpsQuotaNotify" form:"vpsQuotaNotify"`     // 流量提醒阈值，如 "80,95"
	VpsQuotaNotified string `json:"vpsQuotaNotified" form:"vpsQuotaNotified"` // 本周期已提醒过的阈值（内部状态）

	// 三网延迟监测：面板自己 ping 国内三网测点，看这条线对国内用户好不好
	LatencyEnable        bool   `json:"latencyEnable" form:"latencyEnable"`               // 总开关
	LatencyInterval      int    `json:"latencyInterval" form:"latencyInterval"`           // 探测间隔（分钟，已弃用，保留兼容）
	LatencyIntervalSec   int    `json:"latencyIntervalSec" form:"latencyIntervalSec"`     // 探测间隔（秒，支持 1 秒级）
	LatencyRetentionDays int    `json:"latencyRetentionDays" form:"latencyRetentionDays"` // 保留天数
	LatencyTargets       string `json:"latencyTargets" form:"latencyTargets"`             // 自定义测点 JSON（留空用内置）

	// 订阅防泄漏：UA 白名单 / 每 IP 限流 / 违规拉黑
	SubGuardEnable   bool `json:"subGuardEnable" form:"subGuardEnable"`     // 总开关
	SubGuardStrictUA bool `json:"subGuardStrictUA" form:"subGuardStrictUA"` // 只允许常见客户端的 UA
	SubGuardRPM      int  `json:"subGuardRPM" form:"subGuardRPM"`           // 每 IP 每分钟订阅请求上限
	SubGuardBlockMin int  `json:"subGuardBlockMin" form:"subGuardBlockMin"` // 违规 IP 封禁分钟数

	// 流量商店：朋友在 Telegram 里自助下单
	ShopEnable         bool   `json:"shopEnable" form:"shopEnable"`                 // 总开关
	ShopPlans          string `json:"shopPlans" form:"shopPlans"`                   // 套餐/价格 JSON
	ShopPayNote        string `json:"shopPayNote" form:"shopPayNote"`               // 付款说明
	ShopQrUrl          string `json:"shopQrUrl" form:"shopQrUrl"`                   // 微信收款码图片
	ShopQrUrl2         string `json:"shopQrUrl2" form:"shopQrUrl2"`                 // 支付宝收款码图片
	ShopPayMode        string `json:"shopPayMode" form:"shopPayMode"`               // manual=人工确认 / auto=BufPay 自动到账
	ShopBufAid         string `json:"shopBufAid" form:"shopBufAid"`                 // BufPay 应用 aid
	ShopBufSecret      string `json:"shopBufSecret" form:"shopBufSecret"`           // BufPay 应用 secret
	// 支付通道：bufpay=第三方聚合（默认）/ selfpay=自建第四方收款
	ShopPayProvider string `json:"shopPayProvider" form:"shopPayProvider"`
	ShopSelfPayApi  string `json:"shopSelfPayApi" form:"shopSelfPayApi"`   // 自建网关地址，例如 http://127.0.0.1:8088
	ShopSelfPayPid  string `json:"shopSelfPayPid" form:"shopSelfPayPid"`   // 网关商户号
	ShopSelfPayKey  string `json:"shopSelfPayKey" form:"shopSelfPayKey"`   // 网关密钥
	ShopSelfPayWay  string `json:"shopSelfPayWay" form:"shopSelfPayWay"`   // alipay / wxpay
	ShopNotifyHTTPPort int    `json:"shopNotifyHTTPPort" form:"shopNotifyHTTPPort"` // 回调兜底端口（默认 80，0=关闭）
	ShopInboundId      int    `json:"shopInboundId" form:"shopInboundId"`           // 开通时投放到哪个入站（旧字段，单线路）
	ShopInboundIds     []int  `json:"shopInboundIds" form:"shopInboundIds"`         // 投放的入站列表（多线路）；为空时回退到 shopInboundId
	ShopDailyLimit     int    `json:"shopDailyLimit" form:"shopDailyLimit"`         // 每人每天最多下几单
	ShopLimitIp        int    `json:"shopLimitIp" form:"shopLimitIp"`               // 每个客户端限几台设备
	ShopPendingTTL     int    `json:"shopPendingTTL" form:"shopPendingTTL"`         // 未付款订单自动关闭时长（分钟）
	ShopUsageNotify    bool   `json:"shopUsageNotify" form:"shopUsageNotify"`       // 是否给买家推用量/到期提醒

	// 每日邮箱备份：机器整台挂掉时数据还在
	MailBackupEnable    bool   `json:"mailBackupEnable" form:"mailBackupEnable"`       // 开关
	MailBackupTo        string `json:"mailBackupTo" form:"mailBackupTo"`               // 收件邮箱
	MailSMTPHost        string `json:"mailSMTPHost" form:"mailSMTPHost"`               // SMTP 服务器，例如 smtp.qq.com
	MailSMTPPort        int    `json:"mailSMTPPort" form:"mailSMTPPort"`               // 465（SSL）或 587（STARTTLS）
	MailSMTPUser        string `json:"mailSMTPUser" form:"mailSMTPUser"`               // SMTP 账号
	MailSMTPPass        string `json:"mailSMTPPass" form:"mailSMTPPass"`               // SMTP 授权码（不是登录密码）
	MailSMTPFrom        string `json:"mailSMTPFrom" form:"mailSMTPFrom"`               // 发件人，留空=用账号
	MailSMTPInsecure    bool   `json:"mailSMTPInsecure" form:"mailSMTPInsecure"`       // 跳过证书校验（自建服务器才用）
	MailBackupCompress  bool   `json:"mailBackupCompress" form:"mailBackupCompress"`   // 附件压缩成 .gz
	MailBackupEveryDays int    `json:"mailBackupEveryDays" form:"mailBackupEveryDays"` // 每几天发一次（默认 1=每天）
}

// CheckValidKeys 只校验本次真正提交的字段。
// 前端「只提交一部分设置」时（例如三网延迟面板只提交 latency* 四项），
// 没提交的 port/ip 是零值，整份 CheckValid 会误报
// "web port is not a valid port: 0"。
func (s *AllSetting) CheckValidKeys(present map[string]bool) error {
	has := func(k string) bool { return present[k] }

	if has("webListen") && s.WebListen != "" {
		if net.ParseIP(s.WebListen) == nil {
			return common.NewError("web listen is not valid ip:", s.WebListen)
		}
	}
	if has("subListen") && s.SubListen != "" {
		if net.ParseIP(s.SubListen) == nil {
			return common.NewError("Sub listen is not valid ip:", s.SubListen)
		}
	}
	if has("webPort") && (s.WebPort <= 0 || s.WebPort > math.MaxUint16) {
		return common.NewError("web port is not a valid port:", s.WebPort)
	}
	if has("subPort") && (s.SubPort <= 0 || s.SubPort > math.MaxUint16) {
		return common.NewError("Sub port is not a valid port:", s.SubPort)
	}
	// 只有两边都提交了才可能构成冲突
	if has("webPort") && has("subPort") && s.SubPort == s.WebPort && s.SubListen == s.WebListen {
		return common.NewError("Sub and Web could not use same ip:port, ", s.SubListen, ":", s.SubPort, " & ", s.WebListen, ":", s.WebPort)
	}
	if (has("webCertFile") || has("webKeyFile")) && (s.WebCertFile != "" || s.WebKeyFile != "") {
		if _, err := tls.LoadX509KeyPair(s.WebCertFile, s.WebKeyFile); err != nil {
			return common.NewErrorf("cert file <%v> or key file <%v> invalid: %v", s.WebCertFile, s.WebKeyFile, err)
		}
	}
	if (has("subCertFile") || has("subKeyFile")) && (s.SubCertFile != "" || s.SubKeyFile != "") {
		if _, err := tls.LoadX509KeyPair(s.SubCertFile, s.SubKeyFile); err != nil {
			return common.NewErrorf("cert file <%v> or key file <%v> invalid: %v", s.SubCertFile, s.SubKeyFile, err)
		}
	}
	return nil
}

// CheckValid validates all settings in the AllSetting struct, checking IP addresses, ports, SSL certificates, and other configuration values.
func (s *AllSetting) CheckValid() error {
	if s.WebListen != "" {
		ip := net.ParseIP(s.WebListen)
		if ip == nil {
			return common.NewError("web listen is not valid ip:", s.WebListen)
		}
	}

	if s.SubListen != "" {
		ip := net.ParseIP(s.SubListen)
		if ip == nil {
			return common.NewError("Sub listen is not valid ip:", s.SubListen)
		}
	}

	if s.WebPort <= 0 || s.WebPort > math.MaxUint16 {
		return common.NewError("web port is not a valid port:", s.WebPort)
	}

	if s.SubPort <= 0 || s.SubPort > math.MaxUint16 {
		return common.NewError("Sub port is not a valid port:", s.SubPort)
	}

	if (s.SubPort == s.WebPort) && (s.WebListen == s.SubListen) {
		return common.NewError("Sub and Web could not use same ip:port, ", s.SubListen, ":", s.SubPort, " & ", s.WebListen, ":", s.WebPort)
	}

	if s.WebCertFile != "" || s.WebKeyFile != "" {
		_, err := tls.LoadX509KeyPair(s.WebCertFile, s.WebKeyFile)
		if err != nil {
			return common.NewErrorf("cert file <%v> or key file <%v> invalid: %v", s.WebCertFile, s.WebKeyFile, err)
		}
	}

	if s.SubCertFile != "" || s.SubKeyFile != "" {
		_, err := tls.LoadX509KeyPair(s.SubCertFile, s.SubKeyFile)
		if err != nil {
			return common.NewErrorf("cert file <%v> or key file <%v> invalid: %v", s.SubCertFile, s.SubKeyFile, err)
		}
	}

	if !strings.HasPrefix(s.WebBasePath, "/") {
		s.WebBasePath = "/" + s.WebBasePath
	}
	if !strings.HasSuffix(s.WebBasePath, "/") {
		s.WebBasePath += "/"
	}
	if !strings.HasPrefix(s.SubPath, "/") {
		s.SubPath = "/" + s.SubPath
	}
	if !strings.HasSuffix(s.SubPath, "/") {
		s.SubPath += "/"
	}

	if !strings.HasPrefix(s.SubJsonPath, "/") {
		s.SubJsonPath = "/" + s.SubJsonPath
	}
	if !strings.HasSuffix(s.SubJsonPath, "/") {
		s.SubJsonPath += "/"
	}

	if !strings.HasPrefix(s.SubClashPath, "/") {
		s.SubClashPath = "/" + s.SubClashPath
	}
	if !strings.HasSuffix(s.SubClashPath, "/") {
		s.SubClashPath += "/"
	}

	_, err := time.LoadLocation(s.TimeLocation)
	if err != nil {
		return common.NewError("time location not exist:", s.TimeLocation)
	}

	return nil
}
