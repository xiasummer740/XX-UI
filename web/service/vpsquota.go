package service

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/XiaSummer740/XX-UI/database"
	"github.com/XiaSummer740/XX-UI/database/model"
)

// VPS 套餐流量：面板只知道每个入站/客户端的用量，不知道整台 VPS 的套餐额度。
// 这里把「套餐总流量 + 重置日」做成可配置项，并据此算出当前计费周期的用量百分比，
// 到阈值时通过 Telegram 提醒。流量清零仍由现有的「流量重置」任务负责。

// 默认提醒阈值：80% 和 95%
const defaultVPSQuotaNotify = "80,95"

// VPSUsageInbound 是单个入站在当前周期的用量，方便看谁在吃流量。
type VPSUsageInbound struct {
	Id     int    `json:"id"`
	Port   int    `json:"port"`
	Remark string `json:"remark"`
	Used   int64  `json:"used"`
}

// VPSUsage 描述整台 VPS 当前计费周期的流量使用情况。
//
// 两套口径并存，别混：
//   - UsedBytes  = 面板入站统计（Xray 转发的双向字节），历史累计、跨周期不清零，只作参考；
//   - RealUsedBytes = 整机网卡（/proc/net/dev 差分），按 vpsResetDay 归零，与厂商后台同口径，
//     顶部「套餐用量」和阈值提醒都用它。
type VPSUsage struct {
	QuotaBytes int64             `json:"quotaBytes"` // 套餐额度（字节），0 表示未配置
	QuotaGB    float64           `json:"quotaGB"`
	UsedBytes  int64             `json:"usedBytes"`
	Percent    float64           `json:"percent"`
	ResetDay   int               `json:"resetDay"`
	CycleStart int64             `json:"cycleStart"` // 秒
	CycleEnd   int64             `json:"cycleEnd"`   // 秒
	DaysLeft   int               `json:"daysLeft"`
	Thresholds []int             `json:"thresholds"`
	Notified   []int             `json:"notified"`
	Inbounds   []VPSUsageInbound `json:"inbounds"`

	// 整机网卡口径（真实用量）
	RealRxBytes   int64    `json:"realRxBytes"`
	RealTxBytes   int64    `json:"realTxBytes"`
	RealBaseBytes int64    `json:"realBaseBytes"` // 官网校准补偿（统计起点之前的历史部分）
	RealUsedBytes int64    `json:"realUsedBytes"`
	RealSince     int64    `json:"realSince"`  // 这一轮统计的起始时刻（秒）
	RealSource    string   `json:"realSource"` // "netdev"：来自 /proc/net/dev
	NetIfaces     string   `json:"netIfaces"`
	RealPercent   float64  `json:"realPercent"`
	RealOK        bool     `json:"realOk"`
	Warnings      []string `json:"warnings"`
}

// ResetDayOf（1-31）在指定月份的日期，遇到小月自动收敛到当月最后一天。
func resetDayInMonth(year int, month time.Month, day int) time.Time {
	if day < 1 {
		day = 1
	}
	last := time.Date(year, month+1, 0, 0, 0, 0, 0, time.Local).Day()
	if day > last {
		day = last
	}
	return time.Date(year, month, day, 0, 0, 0, 0, time.Local)
}

// currentCycle 返回以 resetDay 为分界的当前计费周期（本地时区）。
func currentCycle(now time.Time, resetDay int) (start, end time.Time) {
	if resetDay < 1 || resetDay > 31 {
		resetDay = 1
	}
	thisMonth := resetDayInMonth(now.Year(), now.Month(), resetDay)
	if !now.Before(thisMonth) {
		start = thisMonth
		end = resetDayInMonth(now.Year(), now.Month()+1, resetDay)
	} else {
		start = resetDayInMonth(now.Year(), now.Month()-1, resetDay)
		end = thisMonth
	}
	return start, end
}

// parseThresholds 解析 "80,95" 这类阈值为升序整数列表。
func parseThresholds(s string) []int {
	out := make([]int, 0, 4)
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		v, err := strconv.Atoi(part)
		if err != nil || v <= 0 || v > 200 {
			continue
		}
		out = append(out, v)
	}
	sort.Ints(out)
	return out
}

// quotaNotifiedState 记录当前周期已经提醒过的阈值，避免重复轰炸。
type quotaNotifiedState struct {
	Cycle string `json:"cycle"`
	Sent  []int  `json:"sent"`
}

// GetVPSUsage 计算当前周期的整机流量用量。
func (s *InboundService) GetVPSUsage() (*VPSUsage, error) {
	var ss SettingService
	quotaGB, err := ss.GetVPSQuotaGB()
	if err != nil {
		quotaGB = 0
	}
	resetDay, err := ss.GetVPSResetDay()
	if err != nil || resetDay < 1 || resetDay > 31 {
		resetDay = 1
	}
	notifyCfg, err := ss.GetVPSQuotaNotify()
	if err != nil || strings.TrimSpace(notifyCfg) == "" {
		notifyCfg = defaultVPSQuotaNotify
	}

	var inbounds []*model.Inbound
	if err := database.GetDB().Model(model.Inbound{}).Find(&inbounds).Error; err != nil {
		return nil, err
	}

	now := time.Now()
	start, end := currentCycle(now, resetDay)

	usage := &VPSUsage{
		QuotaGB:    float64(quotaGB),
		QuotaBytes: int64(quotaGB) * 1024 * 1024 * 1024,
		ResetDay:   resetDay,
		CycleStart: start.Unix(),
		CycleEnd:   end.Unix(),
		DaysLeft:   int(end.Sub(now).Hours() / 24),
		Thresholds: parseThresholds(notifyCfg),
	}
	if usage.DaysLeft < 0 {
		usage.DaysLeft = 0
	}

	for _, ib := range inbounds {
		used := ib.Up + ib.Down
		usage.UsedBytes += used
		usage.Inbounds = append(usage.Inbounds, VPSUsageInbound{
			Id:     ib.Id,
			Port:   ib.Port,
			Remark: ib.Remark,
			Used:   used,
		})
	}
	sort.Slice(usage.Inbounds, func(i, j int) bool { return usage.Inbounds[i].Used > usage.Inbounds[j].Used })

	// 整机网卡口径：这才是厂商后台那个数。取不到（非 Linux / 权限）就明确标出来，
	// 退回入站口径并提示，别让人拿两个不同口径的数对比。
	if rx, tx, base, since, ifaces, err := GetVPSNetUsage(); err == nil {
		usage.RealRxBytes = rx
		usage.RealTxBytes = tx
		usage.RealBaseBytes = base
		usage.RealUsedBytes = rx + tx + base
		usage.RealSince = since
		usage.NetIfaces = ifaces
		usage.RealSource = "netdev"
		usage.RealOK = true
		if since < start.Unix() {
			usage.RealSince = start.Unix()
		}
	} else {
		usage.Warnings = append(usage.Warnings, "整机网卡流量不可用（"+err.Error()+"），当前显示的是入站统计口径")
	}

	// 百分比以真实口径为准；没有真实数据才退回入站合计
	if usage.QuotaBytes > 0 {
		if usage.RealOK {
			usage.RealPercent = float64(usage.RealUsedBytes) / float64(usage.QuotaBytes) * 100
			usage.Percent = usage.RealPercent
		} else {
			usage.Percent = float64(usage.UsedBytes) / float64(usage.QuotaBytes) * 100
			usage.RealPercent = usage.Percent
		}
	}
	// 刚部署/刚进周期时真实计数从 0 起算，看起来会「突然变小」——说清楚原因。
	// 已经用厂商后台的数值校准过（RealBaseBytes>0）就不用再提示了。
	if usage.RealOK && usage.RealBaseBytes == 0 && usage.RealSince > start.Unix() && usage.RealUsedBytes < usage.UsedBytes {
		usage.Warnings = append(usage.Warnings,
			"整机流量从 "+time.Unix(usage.RealSince, 0).Format("01-02 15:04")+" 开始累计（此前没有采样记录），首日数值会偏小；"+
				"可在「VPS 配置」里填入厂商后台显示的已用流量做一次性校准")
	}
	if usage.RealOK && usage.RealBaseBytes > 0 {
		usage.Warnings = append(usage.Warnings,
			"已按厂商后台数值校准，其中 "+formatGB(usage.RealBaseBytes)+" 属于本地开始采样之前的历史部分")
	}
	usage.Notified = s.loadQuotaNotified(start)
	return usage, nil
}

// cycleKey 用作提醒状态的周期标识。
func cycleKey(start time.Time) string {
	return start.Format("2006-01-02")
}

func (s *InboundService) loadQuotaNotified(start time.Time) []int {
	var ss SettingService
	raw, err := ss.GetVPSQuotaNotified()
	if err != nil || raw == "" {
		return nil
	}
	var st quotaNotifiedState
	if err := json.Unmarshal([]byte(raw), &st); err != nil {
		return nil
	}
	if st.Cycle != cycleKey(start) {
		return nil
	}
	return st.Sent
}

// CheckVPSQuota 检查是否越过阈值，越过了就发 Telegram 提醒。
// 返回本次新提醒的阈值列表。同一周期内同一阈值只提醒一次。
func (s *InboundService) CheckVPSQuota(tgbot *Tgbot) ([]int, error) {
	var ss SettingService
	usage, err := s.GetVPSUsage()
	if err != nil {
		return nil, err
	}
	if usage.QuotaBytes <= 0 || len(usage.Thresholds) == 0 {
		return nil, nil
	}

	already := map[int]bool{}
	for _, v := range usage.Notified {
		already[v] = true
	}

	var newly []int
	for _, th := range usage.Thresholds {
		if usage.Percent >= float64(th) && !already[th] {
			newly = append(newly, th)
		}
	}
	if len(newly) == 0 {
		return nil, nil
	}

	start := time.Unix(usage.CycleStart, 0)
	sent := append(append([]int{}, usage.Notified...), newly...)
	sort.Ints(sent)
	if bs, err := json.Marshal(quotaNotifiedState{Cycle: cycleKey(start), Sent: sent}); err == nil {
		_ = ss.SetVPSQuotaNotified(string(bs))
	}

	if tgbot != nil {
		msg := fmt.Sprintf(
			"⚠️ VPS 流量提醒\n已用 %s / %s（%.1f%%）\n本周期：%s → %s\n剩余 %d 天",
			formatGB(usage.UsedBytes), formatGB(usage.QuotaBytes), usage.Percent,
			start.Format("2006-01-02"), time.Unix(usage.CycleEnd, 0).Format("2006-01-02"),
			usage.DaysLeft)
		tgbot.SendMsgToTgbotAdmins(msg)
	}
	return newly, nil
}

// formatGB 把字节数格式化成易读的大小。
func formatGB(b int64) string {
	const gb = 1024 * 1024 * 1024
	if b >= gb {
		return fmt.Sprintf("%.2f GB", float64(b)/gb)
	}
	return fmt.Sprintf("%.2f MB", float64(b)/1024/1024)
}
