package job

import (
	"fmt"
	"strings"
	"time"

	"github.com/XiaSummer740/XX-UI/web/service"
)

// VPSProbeWatchJob 每 30 秒做两件事：
//
//  1. 检查探针是否超时未上报。面板自己跑在这台 VPS 上，进程活着就说明机器没死，
//     所以「面板能响应前端、却收不到探针上报」这个组合，基本只可能是家宽侧（软路由、
//     宽带、探针进程）出了问题，或者整条路径被整体封死。
//  2. 把攒下的状态跃迁推到 Telegram。上报接口是免登录路由，保持轻量；
//     而跃迁也可能由超时判定产生，那条路径里没有可用的请求上下文。
type VPSProbeWatchJob struct {
	tgbotService service.Tgbot
}

// NewVPSProbeWatchJob 创建任务实例。
func NewVPSProbeWatchJob() *VPSProbeWatchJob {
	return new(VPSProbeWatchJob)
}

// Run 执行一次超时判定与告警推送。
func (j *VPSProbeWatchJob) Run() {
	var ss service.SettingService
	service.CheckVPSProbeTimeout(ss.GetVPSProbeTimeout())

	// 探针告警推送默认关闭（2026-12-05 老板定：家宽探针已停，推的全是「探针失联」假警报）。
	// 关闭期间不消费告警事件，状态文件里的 alerted 保持不变：以后打开开关，第一轮就会把
	// 当时的真实异常推出来，不会因为关闭期间被静默消费而漏掉。
	// 要恢复推送：settings 表写 vpsProbeAlertEnable=1，并把家宽探针重新跑起来。
	if !ss.GetVPSProbeAlertEnabled() {
		return
	}

	// 推不推由 service 判定：partial 要持续满 3 分钟、同一异常只推一次、
	// 没推过告警就不推「已恢复」。详见 service.TakeVPSProbeAlert。
	ev, ok := service.TakeVPSProbeAlert(0)
	if !ok {
		return
	}

	tgBot := j.tgbotService.NewTgbot()
	if tgBot == nil {
		return
	}
	tgBot.SendMsgToTgbotAdmins(buildVPSProbeMessage(ev))
}

// probeStatusLabel 把内部状态码翻成人话。
func probeStatusLabel(s string) string {
	switch s {
	case service.VPSProbeOK:
		return "正常"
	case service.VPSProbePartial:
		return "部分端口不通"
	case service.VPSProbeBlocked:
		return "业务端口全不通"
	case service.VPSProbeSilent:
		return "探针失联"
	default:
		return "未接入"
	}
}

// buildVPSProbeMessage 拼一条能一眼判断的告警。
func buildVPSProbeMessage(ev service.VPSProbeEvent) string {
	var b strings.Builder

	switch ev.To {
	case service.VPSProbeOK:
		b.WriteString("✅ 节点已恢复\n")
	case service.VPSProbeBlocked:
		b.WriteString("🚨 节点业务端口全部不可用\n")
	case service.VPSProbePartial:
		b.WriteString("⚠️ 部分端口不可用（已连续三轮确认，且已持续超过 3 分钟）\n")
	case service.VPSProbeSilent:
		b.WriteString("📡 探针失联，节点状态未知\n")
	default:
		b.WriteString("节点状态变化\n")
	}

	b.WriteString(fmt.Sprintf("状态：%s → %s\n", probeStatusLabel(ev.From), probeStatusLabel(ev.To)))
	if ev.Note != "" {
		b.WriteString("明细：" + ev.Note + "\n")
	}
	b.WriteString("时间：" + time.Unix(ev.At, 0).Format("01-02 15:04:05") + "\n")

	switch ev.To {
	case service.VPSProbeBlocked:
		b.WriteString("\n判定：管理端口仍可达，属于端口级封锁")
		b.WriteString("\n建议：换端口 / 上 CDN / 换 IP")
	case service.VPSProbeSilent:
		b.WriteString("\n判定：面板自身在线，问题在家宽侧或整条路径")
		b.WriteString("\n建议：先看软路由与探针进程，再确认 IP 是否整体被封")
	case service.VPSProbePartial:
		b.WriteString("\n判定：这些端口连续 3 轮、且持续 3 分钟以上没能走通，不是单轮抖动")
		b.WriteString("\n建议：看面板端口卡片里的失败原因；先确认 xray 是否在跑、入站是否启用")
	case service.VPSProbeOK:
		b.WriteString("\n全部探测端口已恢复，走完整 REALITY 隧道出网验证通过")
	}

	return b.String()
}
