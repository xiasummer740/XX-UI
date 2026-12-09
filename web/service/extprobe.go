package service

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/XiaSummer740/XX-UI/database"
	"github.com/XiaSummer740/XX-UI/database/model"
	"github.com/XiaSummer740/XX-UI/logger"
)

// 外部多点实测：从 check-host.net 的多个地区节点去连你的节点端口，
// 拿到「别人连你要多久」的真实数字。
//
// 服务端自己测自己永远是 0-2ms，对用户没有任何参考意义，
// 所以这里借外部探针节点来量真实网络路径。

const (
	extProbeStateKey = "externalProbeState"
	// 同一节点两次外部实测的最小间隔
	extProbeInterval = 15 * time.Minute
	// 每轮最多测几个节点（check-host 有速率限制，别打太狠）
	extProbePerRound = 4
)

// 优先使用离中国用户近的探针节点，数字才有参考价值
var extProbePreferredNodes = []string{
	"hk1.node.check-host.net",
	"jp1.node.check-host.net",
	"sg1.node.check-host.net",
	"in1.node.check-host.net",
	"vn1.node.check-host.net",
}

// ExtProbeNode 是单个外部探针节点的结果。
type ExtProbeNode struct {
	Node    string `json:"node"`
	Country string `json:"country"`
	Ms      int64  `json:"ms"`
	Err     string `json:"err,omitempty"`
}

// ExtProbe 是某个节点的外部实测汇总。
type ExtProbe struct {
	At    int64          `json:"at"`
	Nodes []ExtProbeNode `json:"nodes"`
	MinMs int64          `json:"minMs"`
	AvgMs int64          `json:"avgMs"`
	MaxMs int64          `json:"maxMs"`
	Fail  int            `json:"fail"`
	Host  string         `json:"host"`
}

func (s *InboundService) loadExtProbeState() map[int]ExtProbe {
	state := map[int]ExtProbe{}
	var ss SettingService
	raw, err := ss.getString(extProbeStateKey)
	if err != nil || raw == "" {
		return state
	}
	_ = json.Unmarshal([]byte(raw), &state)
	if state == nil {
		state = map[int]ExtProbe{}
	}
	return state
}

func (s *InboundService) saveExtProbeState(state map[int]ExtProbe) {
	bs, err := json.Marshal(state)
	if err != nil {
		return
	}
	var ss SettingService
	_ = ss.setString(extProbeStateKey, string(bs))
}

// ExtProbeSnapshot 供面板读取。
func (s *InboundService) ExtProbeSnapshot() map[int]ExtProbe {
	return s.loadExtProbeState()
}

func extProbeHTTP() *http.Client {
	return &http.Client{Timeout: 15 * time.Second}
}

// queryCheckHost 触发一次 check-tcp，并轮询结果。
func queryCheckHost(host string, port int) ([]ExtProbeNode, error) {
	client := extProbeHTTP()
	target := fmt.Sprintf("%s:%d", host, port)
	// 优先挑离中国用户近的亚洲探针节点
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("https://check-host.net/check-tcp?host=%s", target))
	for _, n := range extProbePreferredNodes {
		sb.WriteString("&node=" + n)
	}
	createURL := sb.String()

	req, err := http.NewRequest(http.MethodGet, createURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "XX-UI external probe")

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))

	var create struct {
		OK        int            `json:"ok"`
		RequestID string         `json:"request_id"`
		Nodes     map[string]any `json:"nodes"`
		Error     string         `json:"error"`
	}
	if err := json.Unmarshal(body, &create); err != nil {
		return nil, fmt.Errorf("解析 check-host 响应失败: %v", err)
	}
	if create.RequestID == "" {
		return nil, fmt.Errorf("check-host 未返回 request_id: %s", create.Error)
	}

	// 结果要几秒才齐，轮询几次把先到的收下来
	results := map[string]ExtProbeNode{}
	seen := map[string]map[string]any{}
	for attempt := 0; attempt < 5; attempt++ {
		time.Sleep(2500 * time.Millisecond)
		rreq, _ := http.NewRequest(http.MethodGet,
			"https://check-host.net/check-result/"+create.RequestID, nil)
		rreq.Header.Set("Accept", "application/json")
		rreq.Header.Set("User-Agent", "XX-UI external probe")
		rresp, err := client.Do(rreq)
		if err != nil {
			continue
		}
		rbody, _ := io.ReadAll(io.LimitReader(rresp.Body, 1<<20))
		_ = rresp.Body.Close()

		var raw map[string]any
		if err := json.Unmarshal(rbody, &raw); err != nil {
			continue
		}
		for nodeName, v := range raw {
			seen[nodeName] = map[string]any{"raw": v}
			item := ExtProbeNode{Node: nodeName}
			item.Country = extProbeCountry(create.Nodes, nodeName)
			switch data := v.(type) {
			case []any:
				if len(data) == 0 {
					continue // 还没出结果
				}
				if m, ok := data[0].(map[string]any); ok {
					if t, ok2 := m["time"].(float64); ok2 {
						item.Ms = int64(t * 1000)
					}
					if e, ok2 := m["error"].(string); ok2 {
						item.Err = e
					}
				}
			default:
				continue
			}
			results[nodeName] = item
		}
		if len(results) >= 3 {
			break
		}
	}

	out := make([]ExtProbeNode, 0, len(results))
	for _, item := range results {
		out = append(out, item)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Ms < out[j].Ms })
	if len(out) == 0 {
		return nil, fmt.Errorf("check-host 没返回可用结果")
	}
	return out, nil
}

// extProbeCountry 从 create 响应里取国家代码。
func extProbeCountry(nodes map[string]any, nodeName string) string {
	if nodes == nil {
		return ""
	}
	raw, ok := nodes[nodeName]
	if !ok {
		return ""
	}
	if arr, ok2 := raw.([]any); ok2 && len(arr) > 1 {
		if s, ok3 := arr[1].(string); ok3 {
			return s
		}
	}
	return ""
}

// publicIPv4 返回本机公网 IPv4（取不到就返回空）。
func publicIPv4() string {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return ""
	}
	for _, a := range addrs {
		if ipnet, ok := a.(*net.IPNet); ok && !ipnet.IP.IsLoopback() {
			if v4 := ipnet.IP.To4(); v4 != nil && !v4.IsPrivate() {
				return v4.String()
			}
		}
	}
	return ""
}

// RunExternalProbes 每轮挑最久没测过的若干个节点做外部实测。
func (s *InboundService) RunExternalProbes() {
	host := publicIPv4()
	if host == "" {
		return
	}
	var inbounds []*model.Inbound
	if err := database.GetDB().Model(model.Inbound{}).Find(&inbounds).Error; err != nil {
		return
	}
	state := s.loadExtProbeState()
	now := time.Now().Unix()

	// 只测启用的入站，按「上次实测时间」从旧到新排序
	type cand struct {
		ib *model.Inbound
		at int64
	}
	var cands []cand
	for _, ib := range inbounds {
		if !ib.Enable {
			continue
		}
		at := state[ib.Id].At
		if now-at < int64(extProbeInterval.Seconds()) {
			continue
		}
		cands = append(cands, cand{ib: ib, at: at})
	}
	sort.Slice(cands, func(i, j int) bool { return cands[i].at < cands[j].at })

	for i, c := range cands {
		if i >= extProbePerRound {
			break
		}
		nodes, err := queryCheckHost(host, c.ib.Port)
		if err != nil {
			continue
		}
		probe := ExtProbe{At: now, Nodes: nodes, Host: fmt.Sprintf("%s:%d", host, c.ib.Port)}
		// 先用中位数把明显异常的抖动（比如某探针节点偶发 1 秒）标出来，
		// 免得一个 1160ms 的毛刺把整行数字拖成「109-1160」
		var vals []int64
		for _, n := range nodes {
			if n.Err == "" && n.Ms >= 3 {
				vals = append(vals, n.Ms)
			}
		}
		var median int64
		if len(vals) > 0 {
			sorted := append([]int64(nil), vals...)
			sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
			median = sorted[len(sorted)/2]
		}
		var sum int64
		var okCount int
		for idx := range probe.Nodes {
			n := &probe.Nodes[idx]
			// 跨地区连一台海外 VPS 不可能 1-2ms，这种是探针自身抖动，剔掉
			if n.Err != "" || n.Ms < 3 {
				probe.Fail++
				continue
			}
			// 超过中位数 3 倍视为偶发毛刺，不计入区间
			if median > 0 && n.Ms > median*3 {
				n.Err = "抖动，已忽略"
				probe.Fail++
				continue
			}
			okCount++
			sum += n.Ms
			if probe.MinMs == 0 || n.Ms < probe.MinMs {
				probe.MinMs = n.Ms
			}
			if n.Ms > probe.MaxMs {
				probe.MaxMs = n.Ms
			}
		}
		if okCount > 0 {
			probe.AvgMs = sum / int64(okCount)
			state[c.ib.Id] = probe
		}
	}
	s.saveExtProbeState(state)
}

// probeStateView 是 /panel/api/inbounds/probeState 的返回结构。
type probeStateView struct {
	Probes map[int]NodeProbeResult `json:"probes"`
	Ext    map[int]ExtProbe        `json:"ext"`
	// 外部探针是否可用（拿到过数据）
	ExtEnabled bool `json:"extEnabled"`
}

// ProbeState 汇总内部实测与外部实测。
func (s *InboundService) ProbeState() probeStateView {
	ext := s.ExtProbeSnapshot()
	return probeStateView{
		Probes:     s.NodeProbeSnapshot(),
		Ext:        ext,
		ExtEnabled: strings.TrimSpace(publicIPv4()) != "" && len(ext) > 0,
	}
}

// ---- 全球可达性（Global Reachability）----
//
// 与 extProbe（测延迟、给节点列表当参考）不同，这里要的是「一张图」：
// 把同一个端口在十几个国家的可达性摆成网格 —— 海外全绿、中国全红，
// 一眼就能看出「服务器没死，死的是国境这条线」。
//
// 它和家宽探针（vpsprobe.go）是互补关系，不是替代关系：
//   - 家宽探针：从中国家庭宽带走完整隧道，回答「我这条线还能不能用」；
//   - 全球可达性：从海外十几个国家连你的端口，回答「服务器和端口本身是不是好的」。
//
// 探针失联 + 全球可达性全绿 = 问题在中国方向（封锁），不是服务器挂了。

// GlobalReachNode 是单个国家/节点的可达性结果。
type GlobalReachNode struct {
	Node    string `json:"node"`
	CC      string `json:"cc"`
	Country string `json:"country"`
	City    string `json:"city"`
	IP      string `json:"ip"`
	OK      bool   `json:"ok"`
	Ms      int64  `json:"ms,omitempty"`
	Err     string `json:"err,omitempty"`
}

// GlobalReach 是一次全球多点可达性实测的汇总。
type GlobalReach struct {
	Host  string            `json:"host"`
	Port  int               `json:"port"`
	At    int64             `json:"at"`
	Open  int               `json:"open"`
	Total int               `json:"total"`
	Nodes []GlobalReachNode `json:"nodes"`
}

// checkHostNodeMeta 是 check-host 节点列表里单个节点的元信息。
type checkHostNodeMeta struct {
	CC      string
	Country string
	City    string
	IP      string
}

const (
	// 同目标两次实测的最小间隔；check-host 免费 API 有速率限制，别打太狠。
	globalReachTTL = 90 * time.Second
	// check-host 节点列表缓存多久（列表很少变）。
	checkHostNodeTTL = 30 * time.Minute
)

var (
	globalReachMu    sync.Mutex
	globalReachCache = map[string]*GlobalReach{}
	globalReachAt    = map[string]time.Time{}

	checkHostNodesMu    sync.Mutex
	checkHostNodesCache map[string]checkHostNodeMeta
	checkHostNodesAt    time.Time

	// 正在进行中的全球可达性实测（key = host:port），防止连点刷出多个后台任务
	globalReachRunning sync.Map
)

// preferredCCs 覆盖性偏好：亚洲优先（离中国用户近，数字更有意义），再补欧美。
var preferredCCs = []string{
	"hk", "jp", "sg", "tw", "kr", "vn", "in", "id", "th", "my",
	"us", "ca", "nl", "de", "fr", "it", "se", "ch", "gb", "ro", "tr", "au", "br", "ru",
}

// loadCheckHostNodes 拉取 check-host 全量节点列表，按节点名返回元信息。
func loadCheckHostNodes() (map[string]checkHostNodeMeta, error) {
	// 缓存命中就先放开锁再返回：下面要发网络请求，
	// 抱着锁做 IO 会把所有并发请求一起拖住（最坏 15 秒 × 排队人数）。
	checkHostNodesMu.Lock()
	if checkHostNodesCache != nil && time.Since(checkHostNodesAt) < checkHostNodeTTL {
		cached := checkHostNodesCache
		checkHostNodesMu.Unlock()
		return cached, nil
	}
	checkHostNodesMu.Unlock()

	client := extProbeHTTP()
	req, _ := http.NewRequest(http.MethodGet, "https://check-host.net/nodes/hosts", nil)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "XX-UI global reachability")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	// nodes/hosts 返回格式：{"nodes":{"at1.node.check-host.net":{"asn":"...","ip":"...","location":["at","Austria","Vienna"]}, ...}}
	var raw struct {
		Nodes map[string]struct {
			ASN      string   `json:"asn"`
			IP       string   `json:"ip"`
			Location []string `json:"location"`
		} `json:"nodes"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, err
	}
	out := map[string]checkHostNodeMeta{}
	for name, n := range raw.Nodes {
		m := checkHostNodeMeta{IP: n.IP}
		if len(n.Location) >= 3 {
			m.CC = n.Location[0]
			m.Country = n.Location[1]
			m.City = n.Location[2]
		}
		out[name] = m
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("check-host 节点列表为空")
	}
	checkHostNodesMu.Lock()
	checkHostNodesCache = out
	checkHostNodesAt = time.Now()
	checkHostNodesMu.Unlock()
	return out, nil
}

// pickGlobalNodes 从全量节点里挑 limit 个不同国家的节点，按 preferredCCs 优先。
func pickGlobalNodes(meta map[string]checkHostNodeMeta, limit int) []string {
	var picked []string
	seen := map[string]bool{}
	for _, cc := range preferredCCs {
		for name, m := range meta {
			if m.CC == cc && !seen[cc] {
				picked = append(picked, name)
				seen[cc] = true
				break
			}
		}
		if len(picked) >= limit {
			return picked
		}
	}
	for name, m := range meta {
		if len(picked) >= limit {
			break
		}
		if seen[m.CC] {
			continue
		}
		picked = append(picked, name)
		seen[m.CC] = true
	}
	return picked
}

// GetGlobalReach 返回缓存的全球可达性结果；没测过或已过期返回 nil。
func GetGlobalReach(host string, port int) *GlobalReach {
	globalReachMu.Lock()
	defer globalReachMu.Unlock()
	key := fmt.Sprintf("%s:%d", host, port)
	if r, ok := globalReachCache[key]; ok && time.Since(globalReachAt[key]) < globalReachTTL {
		return r
	}
	return nil
}

// RunGlobalReachability 触发一次全球多点 TCP 可达性实测并返回结果。
// 带内存缓存：同一 (host,port) 在 globalReachTTL 内重复请求直接返回上次结果。
func RunGlobalReachability(host string, port int) (*GlobalReach, error) {
	key := fmt.Sprintf("%s:%d", host, port)
	globalReachMu.Lock()
	if r, ok := globalReachCache[key]; ok && time.Since(globalReachAt[key]) < globalReachTTL {
		globalReachMu.Unlock()
		return r, nil
	}
	globalReachMu.Unlock()

	meta, err := loadCheckHostNodes()
	if err != nil {
		return nil, err
	}
	names := pickGlobalNodes(meta, 12)
	if len(names) == 0 {
		return nil, fmt.Errorf("没有可用探针节点")
	}

	client := extProbeHTTP()
	target := fmt.Sprintf("%s:%d", host, port)
	var sb strings.Builder
	sb.WriteString("https://check-host.net/check-tcp?host=" + url.QueryEscape(target))
	for _, n := range names {
		sb.WriteString("&node=" + n)
	}
	createURL := sb.String()

	req, err := http.NewRequest(http.MethodGet, createURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "XX-UI global reachability")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	_ = resp.Body.Close()

	var create struct {
		RequestID string `json:"request_id"`
		Error     string `json:"error"`
	}
	if err := json.Unmarshal(body, &create); err != nil {
		return nil, fmt.Errorf("解析 check-host 响应失败: %v", err)
	}
	if create.RequestID == "" {
		return nil, fmt.Errorf("check-host 未返回 request_id: %s", create.Error)
	}

	// 结果要几秒才齐，轮询几次把先到的收下来
	results := map[string]GlobalReachNode{}
	for attempt := 0; attempt < 8; attempt++ {
		time.Sleep(2 * time.Second)
		rreq, _ := http.NewRequest(http.MethodGet,
			"https://check-host.net/check-result/"+create.RequestID, nil)
		rreq.Header.Set("Accept", "application/json")
		rreq.Header.Set("User-Agent", "XX-UI global reachability")
		rresp, err := client.Do(rreq)
		if err != nil {
			continue
		}
		rbody, _ := io.ReadAll(io.LimitReader(rresp.Body, 1<<20))
		_ = rresp.Body.Close()

		var raw map[string]any
		if err := json.Unmarshal(rbody, &raw); err != nil {
			continue
		}
		for nodeName, v := range raw {
			m := meta[nodeName]
			item := GlobalReachNode{Node: nodeName, CC: m.CC, Country: m.Country, City: m.City, IP: m.IP}
			if arr, ok := v.([]any); ok && len(arr) > 0 {
				if obj, ok2 := arr[0].(map[string]any); ok2 {
					if t, ok3 := obj["time"].(float64); ok3 {
						item.OK = true
						item.Ms = int64(t * 1000)
					}
					if e, ok4 := obj["error"].(string); ok4 && e != "" {
						item.Err = e
					}
				}
			}
			results[nodeName] = item
		}
		if len(results) >= len(names) {
			break
		}
	}

	out := &GlobalReach{Host: host, Port: port, At: time.Now().Unix(), Total: len(results)}
	for _, item := range results {
		if item.OK {
			out.Open++
		}
		out.Nodes = append(out.Nodes, item)
	}
	sort.Slice(out.Nodes, func(i, j int) bool { return out.Nodes[i].Ms < out.Nodes[j].Ms })
	if out.Total == 0 {
		return nil, fmt.Errorf("check-host 没有返回结果")
	}

	globalReachMu.Lock()
	globalReachCache[key] = out
	globalReachAt[key] = time.Now()
	globalReachMu.Unlock()
	return out, nil
}

// TriggerGlobalReachability 给 HTTP 接口用：绝不阻塞等实测跑完。
// 返回 (当前能拿到的结果, 是否刚起了后台任务)。
// 结果可能是过期的旧数据 —— 面板先渲染旧图，前端轮询 refresh=0 拿新结果。
func TriggerGlobalReachability(host string, port int) (*GlobalReach, bool) {
	key := fmt.Sprintf("%s:%d", host, port)

	globalReachMu.Lock()
	r := globalReachCache[key]
	fresh := r != nil && time.Since(globalReachAt[key]) < globalReachTTL
	globalReachMu.Unlock()
	if fresh {
		return r, false
	}

	// 同目标只跑一个：连点十次刷新也只会有一次真实测量。
	if _, running := globalReachRunning.LoadOrStore(key, struct{}{}); running {
		return r, false
	}
	go func() {
		defer globalReachRunning.Delete(key)
		if _, err := RunGlobalReachability(host, port); err != nil {
			logger.Warning("全球可达性实测失败 ", key, ": ", err)
		}
	}()
	return r, true
}

// GlobalReachDefaultTarget 返回全球可达性默认测的目标：本机公网 IPv4 + 一个业务端口。
func GlobalReachDefaultTarget() (string, int) {
	host := publicIPv4()
	port := 443
	var inbounds []*model.Inbound
	if err := database.GetDB().Model(model.Inbound{}).
		Where("enable = ?", true).Order("id asc").Find(&inbounds).Error; err == nil && len(inbounds) > 0 {
		if inbounds[0].Port > 0 {
			port = inbounds[0].Port
		}
	}
	return host, port
}
