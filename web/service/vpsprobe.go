package service

import (
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/XiaSummer740/XX-UI/config"
	"github.com/XiaSummer740/XX-UI/database"
	"github.com/XiaSummer740/XX-UI/database/model"
)

// IP / TCP 封锁监测
//
// 背景：GFW 封 IP 有几种截然不同的形态，只靠「节点连不上」这一个信号分不出来：
//
//	① 端口级封锁：整机 IP 还能连（SSH、面板都正常），只有 xray 的业务端口被掐。
//	    这是最常见的一种，用户感知是「节点全红但服务器没死」。
//	② IP 级 TCP 封锁：所有 TCP 端口都 RST，只剩 ICMP 可能还通。
//	③ 整机不可达：ICMP + TCP 全黑，机房掉线、机器宕机、IP 被 null route 都长这样。
//
// 面板跑在这台 VPS 上，自己探自己是没有意义的——必须由外部（家宽侧的软路由）
// 主动上报结果。上报这条路本身就是一条证据链：
//
//	报告能送达到面板 ⇒ VPS 的管理端口（面板自己）此刻是通的
//
// 所以真正的判定不是「能不能连通」，而是「在管理面可达的前提下，业务端口通不通」：
//
//	open == total       → ok
//	0 < open < total    → partial（部分业务端口不通，可能刚开始封）
//	open == 0           → blocked（业务端口全停，但管理面还在 ⇒ 端口级封锁）
//	长时间没有上报      → silent（探针侧或家宽侧失联，也可能是 IP 被整体封死）
//
// 这里刻意不引入 ping 作为主判据：大量机房禁 ping，ping 不通不等于被墙。
// ping 只作为附注字段展示，用于区分「ICMP 被限制」和「TCP 真断了」。

// 探针状态取值。
const (
	VPSProbeOK      = "ok"      // 全部探测端口真实可用
	VPSProbePartial = "partial" // 部分端口不可用
	VPSProbeBlocked = "blocked" // 业务端口全部不可用（管理面仍可达）
	VPSProbeSilent  = "silent"  // 超时未上报
	VPSProbeUnknown = "unknown" // 还没接入探针
)

// 默认超时：多久没收到上报就判定为 silent（秒）。
const defaultVPSProbeTimeout = 180

// 异常跃迁需要连续多少轮才确认。
// 探针 30 秒一轮，单轮抖动（一次 curl 超时、一次 TLS 慢）不能当故障报警 ——
// 否则会出现「18:59:35 报不通、18:59:52 报恢复」这种自相矛盾的推送。
// 正常 → 异常要连续 3 轮（约 90 秒）才认；异常 → 正常立即认，恢复不该被拖延。
// 2026-11-30 提到 3：家宽软路由并发测 6 个端口时会出现「这轮 443 挂、下轮 39760 挂」的轮换抖动，
// 2 轮仍会被随机命中，3 轮基本只剩真实封锁。
const vpsProbeConfirmRounds = 3

// partial（部分端口不通）要持续多久才推 Telegram，单位秒。
// 家宽探针是串行 curl 逐个端口探测，跨境链路偶发抖动就能让单个端口连续几轮不通，
// 生产实测这类抖动绝大多数在 1 分钟内自愈。按闹钟推送会让真故障淹没在噪音里，
// 所以 partial 必须持续满这个时长才推送；blocked / silent 属于真故障，不受此闸限制。
const vpsProbePartialGraceSec = 180

// 历史跃迁最多保留条数。
const vpsProbeHistoryMax = 50

// VPSProbePort 是单个端口的探测结果。
type VPSProbePort struct {
	Port int    `json:"port"`
	Name string `json:"name,omitempty"` // 可读标签，例如 "面板" / "reality"
	TCP  bool   `json:"tcp"`            // 端口 TCP 握手是否成功（只说明 VPS 内核在 listen）
	App  *bool  `json:"app,omitempty"`  // 应用层是否真实可用：REALITY 握手 + VLESS 认证 + 能出网
	RTT  int    `json:"rtt,omitempty"`  // 耗时（毫秒）
	Err  string `json:"err,omitempty"`  // 失败原因（timeout / refused / unreachable）
}

// Usable 判定该端口在「用户视角」是否可用。
// TCP 握手成功只证明 VPS 内核有进程在 listen —— xray 挂了、REALITY 参数错了、
// 入站被停用、出口被墙，握手照样成功，用户却连不上。
// 新探针会上报 app（走完整 REALITY 隧道取回出口 IP 再比对），旧探针只有 tcp，
// 因此有 app 就以 app 为准，没有才退回 tcp。
func (p VPSProbePort) Usable() bool {
	if p.App != nil {
		return *p.App
	}
	return p.TCP
}

// VPSProbeReport 是探针一次上报的内容。
type VPSProbeReport struct {
	Target  string         `json:"target,omitempty"` // 被探测的 IP / 域名
	Ping    bool           `json:"ping"`             // ICMP 是否可达（仅作附注）
	PingRTT int            `json:"pingRtt,omitempty"`
	Ports   []VPSProbePort `json:"ports"`
	Src     string         `json:"src,omitempty"`   // 探针的公网出口 IP（家宽 IP 变了能看出来）
	Iface   string         `json:"iface,omitempty"` // 探针用的 WAN 接口
	Ver     string         `json:"ver,omitempty"`   // 探针脚本版本
}

// VPSProbeEvent 是一次状态跃迁记录。
type VPSProbeEvent struct {
	At   int64  `json:"at"`
	From string `json:"from"`
	To   string `json:"to"`
	Note string `json:"note"`
}

// VPSProbeState 是持久化的探针状态。
type VPSProbeState struct {
	Status     string          `json:"status"`
	PrevStatus string          `json:"prevStatus"`
	Since      int64           `json:"since"`     // 当前状态起始时刻
	LastAt     int64           `json:"lastAt"`    // 最后一次成功上报时刻
	Last       *VPSProbeReport `json:"last"`      // 最后一次上报的明细
	OpenPorts  int             `json:"openPorts"` // 上次上报时可用端口数
	TotalPorts int             `json:"totalPorts"`
	DownTimes  int             `json:"downTimes"` // 累计进入非 ok 状态的次数
	OkSec      int64           `json:"okSec"`     // 累计正常时长（秒）
	BadSec     int64           `json:"badSec"`    // 累计异常时长（秒）
	History    []VPSProbeEvent `json:"history"`
	Pending    []VPSProbeEvent `json:"pending"` // 待推送 TG 的跃迁

	// 防抖：异常跃迁要连续若干轮才确认，见 vpsProbeConfirmRounds。
	PendingStatus string `json:"pendingStatus,omitempty"`
	PendingRounds int    `json:"pendingRounds,omitempty"`
	// Suspect 是「还没确认但确实探测失败」的端口说明，前端可提示「疑似异常」。
	Suspect string `json:"suspect,omitempty"`

	// Alerted 记「已经推过 Telegram 的异常状态」，用于两件事：
	// 1) 同一异常只推一次；2) 只有推过异常才推「已恢复」，避免成对噪音。
	// 见 TakeVPSProbeAlert。
	Alerted   string `json:"alerted,omitempty"`
	AlertedAt int64  `json:"alertedAt,omitempty"`
}

var vpsProbeMu sync.Mutex

func vpsProbePath() string {
	return filepath.Join(config.GetDBFolderPath(), "vpsprobe.json")
}

func loadVPSProbeState() *VPSProbeState {
	raw, err := os.ReadFile(vpsProbePath())
	if err != nil {
		return nil
	}
	var st VPSProbeState
	if err := json.Unmarshal(raw, &st); err != nil {
		return nil
	}
	return &st
}

func saveVPSProbeState(st *VPSProbeState) error {
	bs, err := json.Marshal(st)
	if err != nil {
		return err
	}
	p := vpsProbePath()
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, bs, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

// activeProbePorts 返回「面板里当前启用」的入站端口集合。
// 探针跑在用户自己的软路由上，端口清单是手写在脚本里的，删掉的入站不会自己从脚本里消失，
// 那些端口本来就不该监听，探针报不通会把状态永久压成 partial。查询失败返回 nil（不过滤）。
func activeProbePorts() map[int]bool {
	db := database.GetDB()
	if db == nil {
		return nil
	}
	var rows []struct {
		Port   int
		Enable bool
	}
	if err := db.Model(&model.Inbound{}).Select("port", "enable").Find(&rows).Error; err != nil {
		return nil
	}
	m := make(map[int]bool, len(rows))
	for _, r := range rows {
		if r.Enable && r.Port > 0 {
			m[r.Port] = true
		}
	}
	if len(m) == 0 {
		return nil
	}
	return m
}

// judgeVPSProbe 按端口连通情况给出状态。
// 调用方保证「报告已经到达面板」，因此管理端口一律视为可达。
func judgeVPSProbe(r *VPSProbeReport) (status string, open, total int) {
	// 先按启用入站过滤掉探针脚本里的僵尸端口，probeNote 与前端读的都是过滤后的 r.Ports。
	if live := activeProbePorts(); live != nil {
		kept := make([]VPSProbePort, 0, len(r.Ports))
		for _, p := range r.Ports {
			if live[p.Port] {
				kept = append(kept, p)
			}
		}
		if len(kept) > 0 {
			r.Ports = kept
		}
	}
	total = len(r.Ports)
	for _, p := range r.Ports {
		if p.Usable() {
			open++
		}
	}
	switch {
	case total == 0:
		// 没配端口，只能靠 ping 兜底（不推荐，仅为兼容手搓上报）
		if r.Ping {
			return VPSProbeOK, 0, 0
		}
		return VPSProbeBlocked, 0, 0
	case open == total:
		return VPSProbeOK, open, total
	case open == 0:
		return VPSProbeBlocked, open, total
	default:
		return VPSProbePartial, open, total
	}
}

// errLabel 把探针上报的失败码翻成人话。
// 新版探针按 curl 退出码分类：timeout(28) / refused(7) / tls(35) / proxy(97) /
// egress(隧道通但出口 IP 不符) / no-socks(该端口没配本地 socks 映射) / exitNN；
// 旧版脚本一律写死 unreachable，保留兜底。
func errLabel(e string) string {
	switch e {
	case "":
		return ""
	case "unreachable":
		return "不可达"
	case "timeout":
		return "超时"
	case "refused":
		return "连接被拒"
	case "tls":
		return "TLS握手失败"
	case "proxy":
		return "本地socks不可用"
	case "egress":
		return "出口IP不符"
	case "no-socks":
		return "缺本地socks映射"
	}
	if strings.HasPrefix(e, "exit") {
		return "curl退出码" + strings.TrimPrefix(e, "exit")
	}
	return e
}

// probeNote 生成跃迁说明，直接进 TG 消息和前端历史列表。
func probeNote(r *VPSProbeReport, status string, open, total int) string {
	if r == nil {
		return ""
	}
	var closed []string
	for _, p := range r.Ports {
		if !p.Usable() {
			name := fmt.Sprintf("%d", p.Port)
			if p.Name != "" {
				name = fmt.Sprintf("%d(%s)", p.Port, p.Name)
			}
			if p.Err != "" {
				name += " " + errLabel(p.Err)
			}
			closed = append(closed, name)
		}
	}
	switch status {
	case VPSProbeOK:
		return fmt.Sprintf("%d/%d 端口真实可用", open, total)
	case VPSProbePartial:
		return fmt.Sprintf("%d/%d 端口真实可用，不可用：%s", open, total, strings.Join(closed, "、"))
	case VPSProbeBlocked:
		return fmt.Sprintf("业务端口全部不可用：%s", strings.Join(closed, "、"))
	}
	return ""
}

// RecordVPSProbe 记录一次探针上报，返回最新状态和「是否发生了跃迁」。
// 探针时钟可能不准，一律用服务端时间做判据。
func RecordVPSProbe(r *VPSProbeReport) (*VPSProbeState, bool) {
	vpsProbeMu.Lock()
	defer vpsProbeMu.Unlock()

	now := time.Now()
	st := loadVPSProbeState()
	if st == nil {
		st = &VPSProbeState{Status: VPSProbeUnknown, Since: now.Unix()}
	}

	prev := st.Status
	// 累计时长：单次间隔超过 10 分钟按 10 分钟算，防止机器睡了一夜把统计拉歪。
	if st.LastAt > 0 {
		d := now.Unix() - st.LastAt
		if d < 0 {
			d = 0
		}
		if d > 600 {
			d = 600
		}
		if prev == VPSProbeOK {
			st.OkSec += d
		} else {
			st.BadSec += d
		}
	}

	status, open, total := judgeVPSProbe(r)
	st.Last = r
	st.LastAt = now.Unix()
	st.OpenPorts = open
	st.TotalPorts = total

	changed := status != prev
	if changed && status != VPSProbeOK {
		// 异常跃迁先挂起，连续 N 轮都异常才认。
		if st.PendingStatus == status {
			st.PendingRounds++
		} else {
			st.PendingStatus = status
			st.PendingRounds = 1
		}
		if st.PendingRounds < vpsProbeConfirmRounds {
			// 只更新心跳与明细，状态保持上一轮已确认的值，避免单轮抖动刷屏。
			st.LastAt = now.Unix()
			st.Last = r
			st.Suspect = probeNote(r, status, open, total)
			_ = saveVPSProbeState(st)
			return st, false
		}
	}
	if changed {
		st.PendingStatus = ""
		st.PendingRounds = 0
		st.Suspect = ""
		st.PrevStatus = prev
		st.Status = status
		st.Since = now.Unix()
		if status != VPSProbeOK {
			st.DownTimes++
		}
		if prev != VPSProbeUnknown || status != VPSProbeOK {
			ev := VPSProbeEvent{
				At:   now.Unix(),
				From: prev,
				To:   status,
				Note: probeNote(r, status, open, total),
			}
			st.History = append(st.History, ev)
			if len(st.History) > vpsProbeHistoryMax {
				st.History = st.History[len(st.History)-vpsProbeHistoryMax:]
			}
			st.Pending = append(st.Pending, ev)
			if len(st.Pending) > 20 {
				st.Pending = st.Pending[len(st.Pending)-20:]
			}
		}
	} else {
		// 本轮与已确认状态一致：清掉挂起的疑似异常。
		st.PendingStatus = ""
		st.PendingRounds = 0
		st.Suspect = ""
	}

	_ = saveVPSProbeState(st)
	return st, changed
}

// CheckVPSProbeTimeout 判断是否已经太久没有上报。
// 只在「上一次状态不是 silent」时触发一次跃迁，避免反复刷 TG。
func CheckVPSProbeTimeout(timeoutSec int) (*VPSProbeState, bool) {
	if timeoutSec <= 0 {
		timeoutSec = defaultVPSProbeTimeout
	}
	vpsProbeMu.Lock()
	defer vpsProbeMu.Unlock()

	st := loadVPSProbeState()
	if st == nil || st.Status == VPSProbeUnknown || st.Status == VPSProbeSilent {
		return st, false
	}
	now := time.Now()
	if st.LastAt <= 0 || now.Unix()-st.LastAt <= int64(timeoutSec) {
		return st, false
	}

	prev := st.Status
	overdue := now.Unix() - st.LastAt
	st.BadSec += overdue
	st.PrevStatus = prev
	st.Status = VPSProbeSilent
	st.Since = st.LastAt + int64(timeoutSec)
	st.DownTimes++

	ev := VPSProbeEvent{
		At:   now.Unix(),
		From: prev,
		To:   VPSProbeSilent,
		Note: fmt.Sprintf("已 %d 秒没有收到探针上报（面板自身在线）", overdue),
	}
	st.History = append(st.History, ev)
	if len(st.History) > vpsProbeHistoryMax {
		st.History = st.History[len(st.History)-vpsProbeHistoryMax:]
	}
	st.Pending = append(st.Pending, ev)
	_ = saveVPSProbeState(st)
	return st, true
}

// GetVPSProbeStatus 返回当前状态（供前端轮询）。timeoutSec 用于顺带做一次超时判定。
func GetVPSProbeStatus(timeoutSec int) *VPSProbeState {
	st, _ := CheckVPSProbeTimeout(timeoutSec)
	if st == nil {
		return &VPSProbeState{Status: VPSProbeUnknown}
	}
	return st
}

// TakeVPSProbeAlert 判断「此刻该不该往 Telegram 推一条」，该推就返回事件并记账。
// 取代旧的「取走 pending 队列直接推」：那条路会在 1 分钟自愈的抖动上也推一对
// 「告警 + 恢复」，把真故障淹掉。现在的规则：
//   - blocked / silent：真故障，确认后立即推，状态升级（partial→blocked）也推；
//   - partial：必须持续满 graceSec 秒才推，短于阈值的自愈只留在面板历史里；
//   - ok：只有此前推过异常（Alerted 非空）才推「已恢复」，否则静默。
//
// 同一异常只推一次（Alerted 去重）。graceSec <= 0 表示用默认值。
func TakeVPSProbeAlert(graceSec int) (VPSProbeEvent, bool) {
	if graceSec <= 0 {
		graceSec = vpsProbePartialGraceSec
	}

	vpsProbeMu.Lock()
	defer vpsProbeMu.Unlock()

	st := loadVPSProbeState()
	if st == nil || st.Status == VPSProbeUnknown {
		return VPSProbeEvent{}, false
	}
	now := time.Now().Unix()
	note := ""
	if st.Last != nil {
		note = probeNote(st.Last, st.Status, st.OpenPorts, st.TotalPorts)
	}

	switch st.Status {
	case VPSProbeOK:
		if st.Alerted == "" {
			return VPSProbeEvent{}, false
		}
		ev := VPSProbeEvent{At: now, From: st.Alerted, To: VPSProbeOK, Note: note}
		st.Alerted = ""
		st.AlertedAt = 0
		st.Pending = nil
		_ = saveVPSProbeState(st)
		return ev, true

	case VPSProbePartial:
		// 已经有告警在生效（partial 或 blocked）就不重复推，避免降级再报一条。
		if st.Alerted != "" {
			return VPSProbeEvent{}, false
		}
		if now-st.Since < int64(graceSec) {
			return VPSProbeEvent{}, false
		}
		held := now - st.Since
		ev := VPSProbeEvent{
			At:   now,
			From: st.PrevStatus,
			To:   VPSProbePartial,
			Note: fmt.Sprintf("已持续 %d 分 %d 秒；%s", held/60, held%60, note),
		}
		st.Alerted = VPSProbePartial
		st.AlertedAt = now
		st.Pending = nil
		_ = saveVPSProbeState(st)
		return ev, true

	case VPSProbeBlocked, VPSProbeSilent:
		if st.Alerted == st.Status {
			return VPSProbeEvent{}, false
		}
		ev := VPSProbeEvent{At: now, From: st.PrevStatus, To: st.Status, Note: note}
		st.Alerted = st.Status
		st.AlertedAt = now
		st.Pending = nil
		_ = saveVPSProbeState(st)
		return ev, true
	}

	return VPSProbeEvent{}, false
}

// TakeVPSProbePending 取走待推送的跃迁事件（job 用），取走即清空。
func TakeVPSProbePending() []VPSProbeEvent {
	vpsProbeMu.Lock()
	defer vpsProbeMu.Unlock()
	st := loadVPSProbeState()
	if st == nil || len(st.Pending) == 0 {
		return nil
	}
	out := st.Pending
	st.Pending = nil
	_ = saveVPSProbeState(st)
	return out
}

// VPSProbeTokenMatch 校验探针上报令牌。空令牌一律拒绝，避免默认放行。
func VPSProbeTokenMatch(got string) bool {
	var ss SettingService
	want, _ := ss.GetVPSProbeToken()
	want = strings.TrimSpace(want)
	got = strings.TrimSpace(got)
	if want == "" || got == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(want), []byte(got)) == 1
}

// ClearVPSProbe 清空探针状态（改 IP、换探针时用）。
func ClearVPSProbe() error {
	vpsProbeMu.Lock()
	defer vpsProbeMu.Unlock()
	return os.Remove(vpsProbePath())
}
