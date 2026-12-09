package service

import (
	"fmt"
	"os/exec"
	"regexp"
	"strconv"
	"strings"

	"github.com/XiaSummer740/XX-UI/database"
	"github.com/XiaSummer740/XX-UI/database/model"
	"github.com/XiaSummer740/XX-UI/logger"
)

// x-ui 只管生成 xray 配置，不会去动系统防火墙。
// 于是常见问题是：入站起来了、xray 也在监听，但 ufw/iptables 没放行该端口，
// 外部客户端连不上（面板里看不出任何异常）。这个文件负责把端口放行做掉。
//
// 设计原则：
//   - 加的时候只碰自己加的规则（带 "x-ui auto" 注释），别的手工规则一概不动；
//   - 删的时候四道闸全过才动手，见 cleanupFirewallPorts；
//   - 幂等：先读 ufw 状态，已有规则就跳过；
//   - 失败不阻断：防火墙操作出错只记日志，不影响入站本身的创建。

// fwResult 是同步防火墙的汇总结果
type fwResult struct {
	FirewallActive bool     `json:"firewallActive"`
	FirewallName   string   `json:"firewallName"`
	Opened         []string `json:"opened"`
	AlreadyOpen    []string `json:"alreadyOpen"`
	Failed         []string `json:"failed"`
	Message        string   `json:"message"`
}

// ufwBinary 返回 ufw 可执行文件路径，找不到返回空串。
// systemd 启动的服务 PATH 往往很短，所以优先用绝对路径。
func ufwBinary() string {
	for _, p := range []string{"/usr/sbin/ufw", "/sbin/ufw", "/usr/bin/ufw", "/bin/ufw"} {
		if _, err := exec.LookPath(p); err == nil {
			return p
		}
	}
	if p, err := exec.LookPath("ufw"); err == nil {
		return p
	}
	return ""
}

// ufwStatus 返回 ufw status 的原始输出。
func ufwStatus(bin string) (string, error) {
	out, err := exec.Command(bin, "status").Output()
	if err != nil {
		return "", err
	}
	return string(out), nil
}

// ufwIsActive 判断 ufw 是否处于启用状态。
func ufwIsActive(status string) bool {
	return strings.Contains(status, "Status: active")
}

// ufwPortAllowed 检查某个 TCP/UDP 端口是否已经在 ufw 里放行。
// 按第一列做精确匹配，避免 443 命中 20443 这种子串误判。
//
// ufw 里同一端口有三种写法，都要认：
//
//	443/tcp   —— 只放行 TCP
//	443/udp   —— 只放行 UDP
//	443       —— 不带协议，TCP/UDP 都放行（`ufw allow 443` 的写法）
func ufwPortAllowed(status string, port int, proto string) bool {
	want := strconv.Itoa(port) + "/" + proto
	bare := strconv.Itoa(port)
	for _, line := range strings.Split(status, "\n") {
		// 兼容 `ufw status numbered` 的 "[ 3] 443 ..." 前缀
		if trimmed := strings.TrimLeft(line, " \t"); strings.HasPrefix(trimmed, "[") {
			if i := strings.Index(trimmed, "] "); i >= 0 {
				line = trimmed[i+2:]
			}
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		// 形如 "8443/tcp (v6)" 的规则
		to := strings.TrimSuffix(strings.TrimSpace(fields[0]), "(v6)")
		if to != want && to != bare {
			continue
		}
		if strings.Contains(strings.ToUpper(strings.Join(fields[1:], " ")), "ALLOW") {
			return true
		}
	}
	return false
}

// udpNeededForProtocol 判断该协议的入站是否需要同时放行 UDP。
func udpNeededForProtocol(protocol string) bool {
	switch protocol {
	case "hysteria", "hysteria2", "tuic", "wireguard":
		return true
	}
	return false
}

// listensPublicly 判断入站是否对外监听（空 / 0.0.0.0 / :: 视为对外）。
func listensPublicly(listen string) bool {
	switch strings.TrimSpace(listen) {
	case "", "0.0.0.0", "::", "::0":
		return true
	}
	return false
}

// ensurePort 在 ufw 里放行单个端口，已放行则跳过。返回 (是否新加了规则, 错误)。
func ensurePort(bin, status string, port int, proto string) (bool, error) {
	if ufwPortAllowed(status, port, proto) {
		return false, nil
	}
	spec := fmt.Sprintf("%d/%s", port, proto)
	cmd := exec.Command(bin, "allow", spec, "comment", "x-ui auto")
	if out, err := cmd.CombinedOutput(); err != nil {
		return false, fmt.Errorf("ufw allow %s 失败: %v (%s)", spec, err, strings.TrimSpace(string(out)))
	}
	return true, nil
}

// openFirewallForInboundPort 在新建入站后尽力放行其端口。
// 任何失败都只记日志，不影响入站创建。
func (s *InboundService) openFirewallForInboundPort(inbound *model.Inbound) {
	if inbound == nil || !inbound.Enable || inbound.Port <= 0 || !listensPublicly(inbound.Listen) {
		return
	}
	bin := ufwBinary()
	if bin == "" {
		logger.Debug("firewall: 未找到 ufw，跳过端口放行 port=", inbound.Port)
		return
	}
	status, err := ufwStatus(bin)
	if err != nil || !ufwIsActive(status) {
		logger.Debug("firewall: ufw 未启用，跳过端口放行 port=", inbound.Port)
		return
	}
	protos := []string{"tcp"}
	if udpNeededForProtocol(string(inbound.Protocol)) {
		protos = append(protos, "udp")
	}
	for _, proto := range protos {
		opened, err := ensurePort(bin, status, inbound.Port, proto)
		if err != nil {
			logger.Warning("firewall: 放行端口失败 port=", inbound.Port, " proto=", proto, " err=", err)
			continue
		}
		if opened {
			logger.Info("firewall: 已自动放行端口 ", inbound.Port, "/", proto)
		}
	}
}

// SyncFirewallPorts 扫描所有启用的入站，把未放行的端口补齐。
// 供面板「通用操作 → 同步防火墙端口」使用。
func (s *InboundService) SyncFirewallPorts() (*fwResult, error) {
	res := &fwResult{FirewallName: "ufw"}
	bin := ufwBinary()
	if bin == "" {
		res.Message = "系统未安装 ufw，未做任何修改（如需自动放行请手动配置防火墙）"
		return res, nil
	}
	status, err := ufwStatus(bin)
	if err != nil {
		return nil, fmt.Errorf("读取 ufw 状态失败: %v", err)
	}
	if !ufwIsActive(status) {
		res.Message = "防火墙未启用，端口本来就可达，无需放行"
		return res, nil
	}
	res.FirewallActive = true

	var inbounds []*model.Inbound
	if err := database.GetDB().Model(model.Inbound{}).Where("enable = ?", true).Find(&inbounds).Error; err != nil {
		return nil, err
	}

	seen := make(map[string]bool)
	for _, ib := range inbounds {
		if ib.Port <= 0 || !listensPublicly(ib.Listen) {
			continue
		}
		protos := []string{"tcp"}
		if udpNeededForProtocol(string(ib.Protocol)) {
			protos = append(protos, "udp")
		}
		for _, proto := range protos {
			spec := fmt.Sprintf("%d/%s", ib.Port, proto)
			if seen[spec] {
				continue
			}
			seen[spec] = true
			if ufwPortAllowed(status, ib.Port, proto) {
				res.AlreadyOpen = append(res.AlreadyOpen, spec)
				continue
			}
			opened, err := ensurePort(bin, status, ib.Port, proto)
			if err != nil || !opened {
				res.Failed = append(res.Failed, spec)
				continue
			}
			res.Opened = append(res.Opened, spec)
			// 放行后需要刷新一次状态，避免重复添加
			if st, err2 := ufwStatus(bin); err2 == nil {
				status = st
			}
		}
	}

	if len(res.Opened) == 0 {
		res.Message = fmt.Sprintf("全部 %d 个端口都已放行，无需改动", len(res.AlreadyOpen))
	} else {
		res.Message = fmt.Sprintf("已放行 %d 个端口，%d 个原本已放行", len(res.Opened), len(res.AlreadyOpen))
	}
	return res, nil
}

// ---------------------------------------------------------------------------
// 失效规则清理
//
// 背景：删入站不会自己关端口，ufw 规则越积越多，最后没人说得清哪些端口还活着。
// 但「没人监听就删」是危险的 —— VPS 上可能还跑着别的项目，只是当时服务没起。
//
// 所以一条规则要同时过四道闸才会被自动删除：
//
//	闸1 规则注释必须是本面板写的 "x-ui auto"
//	    → 手敲的规则、别的项目加的规则永远不会被自动删
//	闸2 该端口不属于任何一张入站表(含已禁用的)
//	    → 禁用不等于删除，随时可能重新启用
//	闸3 该端口当前没有任何进程在监听
//	    → 服务临时挂着、或已被别的项目接管，都不动
//	闸4 不是端口范围 / 应用 profile 规则（30000:31000 这种看不懂就不动）
//
// 过不了闸1的规则不会消失，只会进 NeedReview 交给人工判断。
// ---------------------------------------------------------------------------

// ufwRuleRe 匹配 ufw 状态表的放行行。注意 `ufw status` 只写 `ALLOW`，
// 带 `IN` 的 `ALLOW IN` 是 `ufw status verbose` 的写法，两种都要认：
//
//	`[12] 38185/tcp  ALLOW IN  Anywhere  # x-ui auto`
//	`38185/tcp       ALLOW     Anywhere  # x-ui auto`
var ufwRuleRe = regexp.MustCompile(`^(?:\[\s*(\d+)\]\s+)?(\S+)\s+ALLOW(?:\s+IN)?\s+(.+)$`)

// fwCleanupItem 是一条候选清理的 ufw 规则。
type fwCleanupItem struct {
	Num   int    `json:"num"`
	Spec  string `json:"spec"` // 原样保留，删的时候要用它（裸端口和带协议是两种写法）
	Port  int    `json:"port"`
	Proto string `json:"proto"`
	V6    bool   `json:"v6"`
	Why   string `json:"why"`
}

// fwCleanupPlan 是清理前的体检结果。
type fwCleanupPlan struct {
	FirewallActive bool            `json:"firewallActive"`
	Auto           []fwCleanupItem `json:"auto"`       // 本面板加的，可安全删除
	NeedReview     []fwCleanupItem `json:"needReview"` // 无本面板签名，需人工确认
	InUse          []string        `json:"inUse"`      // 被入站表占用的端口，永不参与
	Message        string          `json:"message"`
}

// splitUFWSpec 把 `443`、`443/tcp`、`30000:31000/udp` 拆成端口和协议。
// 端口范围与应用 profile 返回 port=0，表示「不参与自动清理」。
func splitUFWSpec(spec string) (int, string) {
	proto := "any"
	body := spec
	if i := strings.Index(body, "/"); i >= 0 {
		proto = body[i+1:]
		body = body[:i]
	}
	port, err := strconv.Atoi(body)
	if err != nil || port <= 0 {
		return 0, proto
	}
	return port, proto
}

// parseUFWRules 解析 `ufw status numbered` 输出里的放行规则。
func parseUFWRules(status string) []fwCleanupItem {
	var out []fwCleanupItem
	for _, line := range strings.Split(status, "\n") {
		m := ufwRuleRe.FindStringSubmatch(strings.TrimSpace(line))
		if m == nil {
			continue
		}
		num, _ := strconv.Atoi(m[1])
		rawSpec := m[2]
		rest := m[3]
		v6 := strings.Contains(rawSpec, "(v6)") || strings.Contains(rest, "(v6)")
		spec := strings.TrimSpace(strings.ReplaceAll(rawSpec, "(v6)", ""))
		var comment string
		if i := strings.LastIndex(rest, "#"); i >= 0 {
			comment = strings.TrimSpace(rest[i+1:])
		}
		port, proto := splitUFWSpec(spec)
		out = append(out, fwCleanupItem{Num: num, Spec: spec, Port: port, Proto: proto, V6: v6, Why: comment})
	}
	return out
}

// listeningPortSpecs 返回当前所有监听中的 `proto/端口`（含 tcp 与 udp）。
// 读不到就返回空表 —— 空表会让闸3 全部放行，所以调用方要先判断 ss 是否可用。
func listeningPortSpecs() (map[string]bool, bool) {
	out, err := exec.Command("ss", "-H", "-ltnup").Output()
	if err != nil {
		return map[string]bool{}, false
	}
	m := make(map[string]bool)
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line)
		if len(f) < 5 {
			continue
		}
		proto := f[0]
		if proto != "tcp" && proto != "udp" {
			continue
		}
		local := f[4]
		i := strings.LastIndex(local, ":")
		if i < 0 {
			continue
		}
		port := local[i+1:]
		if port == "" || port == "*" {
			continue
		}
		m[proto+"/"+port] = true
		m["any/"+port] = true
	}
	return m, true
}

// portIsInUse 判断端口是否正被某个进程监听。proto 为 "any" 时 tcp/udp 都算。
func portIsInUse(port int, proto string, listening map[string]bool) bool {
	p := strconv.Itoa(port)
	if listening["any/"+p] {
		return true
	}
	if proto == "any" {
		return listening["tcp/"+p] || listening["udp/"+p]
	}
	return listening[proto+"/"+p]
}

// FirewallCleanupPlan 体检 ufw 里的失效放行规则，不做任何修改。
func (s *InboundService) FirewallCleanupPlan() (*fwCleanupPlan, error) {
	plan := &fwCleanupPlan{Auto: []fwCleanupItem{}, NeedReview: []fwCleanupItem{}, InUse: []string{}}
	bin := ufwBinary()
	if bin == "" {
		plan.Message = "系统未安装 ufw，没有可清理的规则"
		return plan, nil
	}
	status, err := ufwStatus(bin)
	if err != nil {
		return nil, fmt.Errorf("读取 ufw 状态失败: %v", err)
	}
	if !ufwIsActive(status) {
		plan.Message = "防火墙未启用，端口本来就全部可达，无需清理"
		return plan, nil
	}
	plan.FirewallActive = true

	// 闸2 数据：入站表里出现过的端口（不管启用与否）
	var inbounds []*model.Inbound
	if err := database.GetDB().Model(model.Inbound{}).Find(&inbounds).Error; err != nil {
		return nil, err
	}
	inUsePort := make(map[int]bool, len(inbounds))
	for _, ib := range inbounds {
		if ib == nil || ib.Port <= 0 {
			continue
		}
		inUsePort[ib.Port] = true
		if ib.Enable {
			plan.InUse = append(plan.InUse, strconv.Itoa(ib.Port))
		}
	}

	// 闸3 数据：监听中的端口。ss 读不到就整体放弃自动清理（宁可不清）
	listening, ssOK := listeningPortSpecs()
	if !ssOK {
		plan.Message = "无法读取系统监听端口(ss 不可用)，为避免误删，本次不做任何清理"
		return plan, nil
	}

	seenSpec := make(map[string]bool)
	for _, r := range parseUFWRules(status) {
		if r.Port == 0 {
			continue // 闸4：端口范围 / 应用 profile，不动
		}
		if seenSpec[r.Spec] {
			continue // v4 与 v6 是同一条规则的两半，去重后删一次就够
		}
		seenSpec[r.Spec] = true

		if r.Port == 22 {
			continue // SSH 永不参与，留一条后悔路
		}
		if inUsePort[r.Port] {
			continue // 闸2
		}
		if portIsInUse(r.Port, "any", listening) {
			continue // 闸3
		}
		if strings.Contains(r.Why, "x-ui auto") {
			plan.Auto = append(plan.Auto, r) // 闸1 过了
		} else {
			plan.NeedReview = append(plan.NeedReview, r)
		}
	}

	// 闸1 的补充：同一个端口只要还有一条「不是本面板加的」规则挂着，
	// 说明这端口可能被别的东西用过，整条端口都不许自动删，降级交人工。
	reviewPort := make(map[int]bool, len(plan.NeedReview))
	for _, r := range plan.NeedReview {
		reviewPort[r.Port] = true
	}
	keptAuto := plan.Auto[:0]
	for _, r := range plan.Auto {
		if reviewPort[r.Port] {
			r.Why = strings.TrimSpace(r.Why + " (同端口还有非本面板规则，降级人工确认)")
			plan.NeedReview = append(plan.NeedReview, r)
			continue
		}
		keptAuto = append(keptAuto, r)
	}
	plan.Auto = keptAuto

	switch {
	case len(plan.Auto) == 0 && len(plan.NeedReview) == 0:
		plan.Message = "没有发现失效规则，防火墙是干净的"
	case len(plan.Auto) == 0:
		plan.Message = fmt.Sprintf("有 %d 条无本面板标记的规则，需要你手动确认", len(plan.NeedReview))
	default:
		plan.Message = fmt.Sprintf("可安全清理 %d 条，另有 %d 条需要人工确认", len(plan.Auto), len(plan.NeedReview))
	}
	return plan, nil
}

// FirewallCleanupApply 执行清理。
// 安全要点：不信任传入的 spec —— 重新跑一次体检，只删「本次体检判定为 Auto」的那部分。
// specs 为空表示删掉全部 Auto 项。
func (s *InboundService) FirewallCleanupApply(specs []string) (deleted, failed []string, err error) {
	plan, err := s.FirewallCleanupPlan()
	if err != nil {
		return nil, nil, err
	}
	if !plan.FirewallActive {
		return nil, nil, fmt.Errorf("防火墙未启用，无需清理")
	}
	bin := ufwBinary()
	want := make(map[string]bool, len(specs))
	for _, sp := range specs {
		want[strings.TrimSpace(sp)] = true
	}
	seen := make(map[string]bool)
	for _, item := range plan.Auto {
		if seen[item.Spec] {
			continue
		}
		seen[item.Spec] = true
		if len(want) > 0 && !want[item.Spec] {
			continue
		}
		out, e := exec.Command(bin, "delete", "allow", item.Spec).CombinedOutput()
		if e != nil {
			failed = append(failed, item.Spec+" "+strings.TrimSpace(string(out)))
			logger.Warning("firewall: 删除规则失败 ", item.Spec, " err=", e)
			continue
		}
		deleted = append(deleted, item.Spec)
		logger.Info("firewall: 已删除失效规则 ", item.Spec)
	}
	return deleted, failed, nil
}

// closeFirewallForInboundPort 在入站被删除后，尽力关掉它独占的端口。
// 只删带 "x-ui auto" 注释的规则；端口还被别的入站占着、或已有别的进程监听，一律不动。
func (s *InboundService) closeFirewallForInboundPort(inbound *model.Inbound) {
	if inbound == nil || inbound.Port <= 0 || inbound.Port == 22 {
		return
	}
	bin := ufwBinary()
	if bin == "" {
		return
	}
	status, err := ufwStatus(bin)
	if err != nil || !ufwIsActive(status) {
		return
	}
	// 闸2：入站表里还有别的条目用这个端口（含已禁用的），不能关
	var others int64
	database.GetDB().Model(model.Inbound{}).Where("port = ? and id <> ?", inbound.Port, inbound.Id).Count(&others)
	if others > 0 {
		logger.Debug("firewall: 端口 ", inbound.Port, " 还被其它入站占用，保留放行规则")
		return
	}
	// 闸3：还有进程在监听（xray 尚未重载完成，或别的项目在用），不能关
	listening, ssOK := listeningPortSpecs()
	if !ssOK {
		return
	}
	if portIsInUse(inbound.Port, "any", listening) {
		logger.Debug("firewall: 端口 ", inbound.Port, " 仍有进程在监听，保留放行规则")
		return
	}
	// 闸1 + 闸4：只删自己加的那几条
	seen := make(map[string]bool)
	for _, r := range parseUFWRules(status) {
		if r.Port != inbound.Port || seen[r.Spec] {
			continue
		}
		seen[r.Spec] = true
		if !strings.Contains(r.Why, "x-ui auto") {
			continue
		}
		if out, e := exec.Command(bin, "delete", "allow", r.Spec).CombinedOutput(); e != nil {
			logger.Warning("firewall: 随入站删除关闭端口失败 ", r.Spec, " ", strings.TrimSpace(string(out)))
			continue
		}
		logger.Info("firewall: 入站已删，关闭端口 ", r.Spec)
	}
}
