package service

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/XiaSummer740/XX-UI/config"
)

// 整机流量（真实口径）：
//
// 面板原来的「套餐用量」取的是所有入站的 up+down 之和，那只是 Xray 转发了多少字节，
// 不是 VPS 厂商计量的那个数，差别有三处：
//
//  1. 口径不同：厂商按网卡出口计量（DMIT 一般取 in/out 双向），Xray 只看得见经过入站的流量，
//     订阅、面板、SSH、系统更新、探针这些都不算在内；
//  2. 周期不同：入站默认 defaultResetMethod=never，历史累计永不归零，
//     而厂商按计费周期（settings.vpsResetDay，例如 22 号）清零；
//  3. 归属不同：同一台机器上非 Xray 业务的流量，入站统计里根本没有。
//
// 这里读 /proc/net/dev 的网卡累计计数，按「差分 + 周期归零」自己累加，
// 得到与宿主机（也就是厂商）同一口径的数字。差分法不受采样频率影响：
// 只要面板进程活着，两次采样之间的字节一个都不会漏；面板重启期间的增量由
// 上一次记录的绝对计数覆盖计算，机器重启后的计数回绕按「当前值即增量」处理。

// vpsNetState 是持久化在数据库目录旁的整机流量状态。
type vpsNetState struct {
	Cycle  string `json:"cycle"`  // 周期标识（cycleStart 的 2006-01-02）
	Rx     int64  `json:"rx"`     // 本周期累计接收（字节）
	Tx     int64  `json:"tx"`     // 本周期累计发送（字节）
	LastRx int64  `json:"lastRx"` // 上次采样的网卡绝对计数
	LastTx int64  `json:"lastTx"`
	LastAt int64  `json:"lastAt"` // 上次采样时刻（秒）
	Since  int64  `json:"since"`  // 本周期开始统计的时刻（秒）
	Ifaces string `json:"ifaces"` // 参与统计的网卡（逗号分隔）
	// BaseUsed 是「官网已用 − 本地网卡累计」的补偿量。
	// 网卡计数只从本次开机开始，本周期开机之前那一段我们采不到；
	// 用户从厂商后台抄一个数进来校准，差额就落在这里，之后照常累加。
	BaseUsed int64 `json:"baseUsed"`
}

var vpsNetMu sync.Mutex

// vpsNetPath 状态文件放在数据库同目录，备份/迁移时跟着走。
func vpsNetPath() string {
	return filepath.Join(config.GetDBFolderPath(), "vpsnet.json")
}

// virtualIfacePrefix 是要排除的虚拟网卡前缀。
// 不排除会把同一个包在 docker0/veth/br- 上重复计数好几遍。
var virtualIfacePrefix = []string{
	"lo", "docker", "veth", "br-", "virbr", "tun", "tap", "wg", "cni",
	"flannel", "cali", "kube", "ifb", "dummy", "vxlan", "tailscale", "zt",
}

func isVirtualIface(name string) bool {
	for _, p := range virtualIfacePrefix {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

// netDevPath 允许用 XUI_NETDEV_PATH 指向一份假的 /proc/net/dev（本机开发/联调时用，生产留空）。
func netDevPath() string {
	if p := os.Getenv("XUI_NETDEV_PATH"); p != "" {
		return p
	}
	return "/proc/net/dev"
}

// readNetDev 汇总 /proc/net/dev 里所有物理网卡的累计收发字节。
// 非 Linux（本机开发环境）没有这个文件，返回错误，调用方按「无数据」处理。
func readNetDev() (rx int64, tx int64, names string, err error) {
	raw, err := os.ReadFile(netDevPath())
	if err != nil {
		return 0, 0, "", err
	}
	var used []string
	lines := strings.Split(string(raw), "\n")
	for _, line := range lines {
		idx := strings.Index(line, ":")
		if idx < 0 {
			continue
		}
		name := strings.TrimSpace(line[:idx])
		if name == "" || name == "Inter-|" || name == "face" || isVirtualIface(name) {
			continue
		}
		fields := strings.Fields(line[idx+1:])
		if len(fields) < 9 {
			continue
		}
		r, err1 := strconv.ParseInt(fields[0], 10, 64)
		t, err2 := strconv.ParseInt(fields[8], 10, 64)
		if err1 != nil || err2 != nil {
			continue
		}
		rx += r
		tx += t
		used = append(used, name)
	}
	if len(used) == 0 {
		return 0, 0, "", errors.New("没有可统计的物理网卡")
	}
	return rx, tx, strings.Join(used, ","), nil
}

// bootTime 用 /proc/uptime 反推开机时刻；读不到就返回零值（调用方按「就是现在」处理）。
func bootTime(now time.Time) time.Time {
	raw, err := os.ReadFile("/proc/uptime")
	if err != nil {
		return time.Time{}
	}
	f := strings.Fields(string(raw))
	if len(f) == 0 {
		return time.Time{}
	}
	sec, err := strconv.ParseFloat(f[0], 64)
	if err != nil || sec <= 0 {
		return time.Time{}
	}
	return now.Add(-time.Duration(sec * float64(time.Second)))
}

func loadVPSNetState() *vpsNetState {
	raw, err := os.ReadFile(vpsNetPath())
	if err != nil {
		return nil
	}
	var st vpsNetState
	if err := json.Unmarshal(raw, &st); err != nil {
		return nil
	}
	return &st
}

func saveVPSNetState(st *vpsNetState) error {
	bs, err := json.Marshal(st)
	if err != nil {
		return err
	}
	p := vpsNetPath()
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, bs, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

// SampleVPSNet 采一次样并累加到当前计费周期。可以被任意频率调用：
// 每次只处理「上次采样 → 现在」的增量，重复调用不会重复计数。
func SampleVPSNet() (*vpsNetState, error) {
	vpsNetMu.Lock()
	defer vpsNetMu.Unlock()
	return sampleVPSNetLocked(time.Now())
}

func sampleVPSNetLocked(now time.Time) (*vpsNetState, error) {
	var ss SettingService
	resetDay, err := ss.GetVPSResetDay()
	if err != nil || resetDay < 1 || resetDay > 31 {
		resetDay = 1
	}
	start, _ := currentCycle(now, resetDay)
	key := cycleKey(start)

	rx, tx, names, err := readNetDev()
	if err != nil {
		return nil, err
	}

	st := loadVPSNetState()
	if st == nil || st.Cycle != key {
		// 新周期（或首次部署）：从此刻的网卡累计值起算。
		// 网卡计数只从本次开机开始，所以能拿到「开机以来的双向流量」；
		// 更早的历史无从回溯（没装 vnstat、也没接过厂商 API），UI 会标出统计起始时刻。
		boot := bootTime(now)
		if boot.After(now) || boot.IsZero() {
			boot = now
		}
		if boot.Before(start) {
			// 开机早于本周期：网卡累计跨越了周期边界，切不出来，只能从此刻起算
			boot = now
			st = &vpsNetState{
				Cycle:  key,
				LastRx: rx,
				LastTx: tx,
				LastAt: now.Unix(),
				Since:  boot.Unix(),
				Ifaces: names,
			}
			return st, saveVPSNetState(st)
		}
		st = &vpsNetState{
			Cycle:  key,
			Rx:     rx,
			Tx:     tx,
			LastRx: rx,
			LastTx: tx,
			LastAt: now.Unix(),
			Since:  boot.Unix(),
			Ifaces: names,
		}
		return st, saveVPSNetState(st)
	}

	if st.LastAt > 0 {
		drx := rx - st.LastRx
		dtx := tx - st.LastTx
		// 计数变小 = 机器重启过（内核计数清零），此时当前值就是开机以来的增量
		if drx < 0 {
			drx = rx
		}
		if dtx < 0 {
			dtx = tx
		}
		st.Rx += drx
		st.Tx += dtx
	}
	st.LastRx = rx
	st.LastTx = tx
	st.LastAt = now.Unix()
	st.Ifaces = names
	if st.Since < start.Unix() {
		st.Since = start.Unix()
	}
	return st, saveVPSNetState(st)
}

// SetVPSNetBase 用「厂商后台此刻显示的周期已用」校准本地采样。
// 补偿量 = 官网已用 − 网卡累计（<0 时归 0，说明本地反而多算了，不往回扣）。
// 之后真实用量 = 网卡累计 + 补偿量，分钟级继续增长，直到下个计费周期清零。
func SetVPSNetBase(usedBytes int64) (int64, error) {
	vpsNetMu.Lock()
	defer vpsNetMu.Unlock()
	st, err := sampleVPSNetLocked(time.Now())
	if err != nil {
		return 0, err
	}
	if usedBytes < 0 {
		usedBytes = 0
	}
	base := usedBytes - (st.Rx + st.Tx)
	if base < 0 {
		base = 0
	}
	st.BaseUsed = base
	return base, saveVPSNetState(st)
}

// GetVPSNetUsage 返回本周期整机网卡用量。会顺带采一次样，保证打开页面看到的是最新值。
// base 是补偿量（官网校准进来的历史部分），调用方用它拼 total = rx + tx + base。
func GetVPSNetUsage() (rx, tx, base, since int64, ifaces string, err error) {
	st, err := SampleVPSNet()
	if err != nil {
		// 采样失败时退回上一次的落盘状态，总比显示 0 强
		if prev := loadVPSNetState(); prev != nil {
			return prev.Rx, prev.Tx, prev.BaseUsed, prev.Since, prev.Ifaces, nil
		}
		return 0, 0, 0, 0, "", err
	}
	return st.Rx, st.Tx, st.BaseUsed, st.Since, st.Ifaces, nil
}
