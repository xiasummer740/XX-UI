# XX-UI — VPS 多节点抗封架构落地设计与开发计划

> 版本：v1.0　日期：2026-11-26　关联模块：`sub/`、`web/service/`、`dbinbound/xray`、`install.sh`
> 上游规格：`F:\summer\vs-code\vps-strategy-spec.md`（VPS 多用户节点部署规格 v1.0）
> 本文不是规格复述，而是「规格 × 现网实况」的落地裁决：哪几条已经做完、哪几条要改代码、哪几条按现架构做不到并给出替代。

**已确认决策（2026-11-26，依据：生产实测 + 代码侦察）**

- **不装 Hiddify Manager / Xboard**（规格 §3.2 方案 A/B）：现网 XX-UI 2.82.1 已承载 9 个入站 / 28 个客户端 / TG 付费开通链，443·8443·8444 全被占用，再装面板必然抢端口。裁决：规格的架构目标（N1–N4 四通道 + 10 分钟恢复）用 XX-UI 现有能力实现，**零迁移**。
- **N1–N4 不是新建四个入站，而是给现有入站重新分工**：N2=`443`(id15)、N3=`8443`(id19)、N4=`8444`(id24，hysteria2)、N1 由 `443` 入站的 `externalProxy` 派生出 IPv6 直连节点（零代码）。
- **「一订阅四节点」不改代码**：订阅查询按 subId 跨入站聚合（`sub/subService.go:175-196` `queryInboundsBySubId`），同一 subId 写进 4 个入站即可一次下发 4 个节点。缺的是「批量建号脚本」，不是后端能力。
- **端口跳跃采用「iptables REDIRECT + 订阅声明范围」**：服务端 Xray hysteria 只监听单端口 `8444`，`20000:30000/udp` 全部 REDIRECT 到 8444；Clash 侧输出 `ports: "20000-30000"`，v2rayN 侧输出 `mport=20000-30000`。xray-core 不需要支持端口范围。
- **禁 BT / 阻断私网已在线生效**，不需要做（见 §2.1 的 routing 实测）。
- **100 Mbps/用户限速只对 TCP 成立**：`Client.SpeedLimit`（KB/s）走 Xray policy level，对 QUIC/UDP 无作用（`web/service/xray.go:281-332` 无协议分支）。hysteria 走额度治理，不假装限速。

---

## 1. 需求概述

一台 DMIT 美国 VPS，IPv4 曾被全段阻断一次，现网 9 个入站（6 个 VLESS-REALITY、1 个 hysteria2、2 个已禁用），28 个客户端（部分手工、部分 TG 机器人付费开通）。目标：**不牺牲 GIA 速度**，把「被封 → 用户可用」的恢复时间压到 10 分钟以内。

要交付的四件事：

1. **四通道 A/B 化**：同一用户一次订阅拿到 v6 / v4 主 / v4 备 / UDP 四条独立通道，客户端 `url-test` 自动选优，端口被封时无需人工换节点。
2. **订阅模板升级**：从「单节点 select + `MATCH,PROXY`」升级到「url-test + `GEOIP,CN,DIRECT`」。
3. **端口跳跃**：UDP 通道从单端口扩到 `20000-30000`，抗单端口 QoS/封禁。
4. **运维闭环**：一键建号（四入站同 subId）、探针端口自动同步、换 IP 清单脚本化、故障定性命令固化。

---

## 2. 现状分析（全部为 2026-11-26 15:10–15:25 生产实测 + 代码证据）

### 2.1 生产基线（实测，非文档抄录）

| 项 | 实测值 | 来源 |
|---|---|---|
| OS / 规格 | Ubuntu 24.04.5 LTS，1 vCPU，956 MB 内存（463 已用），20 G 盘 49% | `ssh` 实测 |
| 面板 / 内核 | x-ui **2.82.1**，Xray **26.4.17**（go1.26.2） | `/usr/local/x-ui/x-ui -v`、`bin/xray-linux-amd64 -version` |
| 入站（xray 运行态） | `443`(5 clients)、`2087`(6)、`21667`(1)、`38185`(1)、`39760`(1)、`8443`(1) 均 vless+tcp+reality；`8444` hysteria version=2（9 clients，仅 UDP）；`37087`/`42720` 未下发（enable=0） | 解析 `/usr/local/x-ui/bin/config.json` |
| REALITY 伪装 | 443 → `www.nvidia.com`；8443 → `www.icloud.com`；shortId 各 1 个 | 入站 `stream_settings` |
| 路由（已生效） | `geoip:private → blocked`、`protocol: bittorrent → blocked`、`api → api` | `config.json` `routing.rules` |
| 限速策略 | `policy.levels` 只有 `"0"`（仅统计），**无任何限速 level 生效** | `config.json` `policy` |
| ufw | active；已放 `8443 tcp+udp`、`8444 tcp+udp`、`443`、`2087/21667/38185/39760`、`2053/2096`；**`20000:30000/udp` 未放** | `ufw status` |
| NAT | `iptables -t nat -S PREROUTING` 只有 `-P ACCEPT`，**无任何端口跳跃规则** | 实测 |
| 订阅端点 | `:2096`，路径 `subPath=/sub/`、`subClashPath=/clash/`、`subJsonPath=/json/`，证书 Let's Encrypt（`/root/cert/admin.xxuidm.taikon.top/`） | settings 表 + curl |
| DNS | `A=179.255.144.221`、`AAAA=2605:52c0:1:ff8:18e6:b1ff:fec1:a885`，**均为直连 IP（灰云 DNS-only）** | 223.5.5.5 DoH |
| 客户端模型 | 28 个 client，**一 client 一 subId**（`8ufvbiwqk5zgufx2` 等 16 位）；`公司用`(inbound 24) subId 为空 → 订阅取不到 | DB 遍历 |
| 中国方向 v4 | 本机 curl `https://179.255.144.221:443` = `000`（链路超时，非服务器侧） | 实测，见 §6 R1 |
| 负载 | load 0.04 / 0.09 / 0.08，uptime 8 天 19 小时 | `uptime` |

### 2.2 关键调用链

**订阅生成（Clash）**：
```
GET /clash/<subId>                              // sub/subController.go:109-110 注册，:213 处理
 └─ SubClashService.GetClash(subId, host)       // sub/subClashService.go:35
     ├─ resolveSubId → queryInboundsBySubId     // sub/subService.go:160 / :175-196  ★跨入站聚合
     ├─ for inbound → GetClients → ClientMatchesSubID   // subClashService.go:64-70
     ├─ getProxies → buildProxy / buildHysteriaProxy    // :128-169 / :171-240 / :247-316
     ├─ 流量聚合（多 client 累加；到期时间不一致则归零）  // :77-97
     └─ ProxyGroups[单 select] + Rules[MATCH,PROXY]      // :107-117  ★改造点
```

**客户端到期/超额禁用（不是独立定时任务）**：
```
@every 10s XrayTrafficJob.Run                    // web/job/xray_traffic_job.go:30
 └─ AddTraffic → autoRenewClients                // web/service/inbound.go:1508 / :1703
     ├─ disableInvalidInbounds                   // :1810（expiry/超额 → enable=false + DelInbound）
     └─ disableInvalidClients                    // :1844（RemoveUser）
```
> ⚠️ `xray_traffic_job.go:31` 在 `!IsXrayRunning()` 时直接 return —— xray 挂了就不会禁用任何人。监控必须覆盖「xray 未运行」。

**限速**：
```
Client.SpeedLimit (KB/s, 0=不限)   // database/model/model.go:171
 └─ xray.go:136-147 取 level；:171-175 写 client.level
     └─ xray.go:281-332 生成 policy.levels["<speed>"]{uplinkOnly,downlinkOnly}
```

**TG 付费开通（已有完整链路）**：
```
/start /buy /orders /usage /inbound /restart   // web/service/tgbot.go:275-278, :664
 └─ case "add_client" → add_client_submit_*    // :1755
     └─ sendClientIndividualLinks + QRLinks    // :1965-1978
订单：CreateOrder → shop_reconcile_job → epay/bufpay 回调  // web/service/shop.go:220、job/shop_reconcile_job.go:16
```

### 2.3 现成可复用件（不要重写）

| 件 | 位置 | 用途 |
|---|---|---|
| 订阅跨入站聚合 | `sub/subService.go:143-196` | 一 subId 多入站 → 一订阅多节点，**本方案柱子** |
| externalProxy 扇出 | `sub/subClashService.go:130-167`、`sub/subService.go:560-593` | 一个入站派生多个入口（用于派生 V6 节点） |
| hysteria2 Clash 条目（含 salamander） | `sub/subClashService.go:247-316` | obfs / sni / skip-cert-verify 已覆盖 |
| 动态限速 policy | `web/service/xray.go:281-332` | 改 DB `SpeedLimit` 即生效，无需改模板 |
| ufw 幂等放行 | `web/service/firewall.go:114` `ensurePort`、`:160` `SyncFirewallPorts` | 扩端口段的样板（现仅单端口） |
| 远程 API + X-API-Key | `web/controller/remote.go:28-35`、`web/middleware/api_key.go:14-28` | 脚本批量建号，免 cookie |
| TG 建号 + 回发订阅 | `tgbot.go:1755`、`:1965-1978` | 规格 §4.3 链路已通 |
| 入站体检 | `web/service/inboundcheck.go:159-316`、`:486-517` | REALITY 公钥 / 链接字段 / subId 空值检查 |
| 日报骨架 | `web/service/healthalert.go:101`、`:153` | 加内容比新建 job 便宜 |
| 禁 BT/私网 | 已在 `xrayTemplateConfig`（生产 config 实测生效）+ `web/html/xray.html:1458-1468` 开关 | 规格 §3.6 已完成 |

### 2.4 表/接口现状

| 关注点 | 现状 | 影响 |
|---|---|---|
| 入站端口 | `Inbound.Port int`（`database/model/model.go:80`），表单 `:min=1 :max=65535`，冲突检测等值比较（`web/service/inbound.go:112-129`） | 无端口段字段，端口跳跃要新增模型/或纯外部脚本 |
| Clash group/rules | 硬编码一组 `PROXY(select)` + `MATCH,PROXY`（`subClashService.go:107-117`） | url-test / GEOIP 分流需改代码 |
| subId 重置 | 无重置接口；改 ID 会进 `prevSubIds`（上限 20，`web/service/subalias.go:74-114`），**旧链继续有效** | 泄漏处置只能手清历史或 `Enable=false` |
| 端口跳跃 | 全仓无 `portRange`/`mport`/`ports`/iptables NAT 实现（`firewall.go` 只做 ufw 单端口） | 全新功能 |
| 探针端口 | 软路由侧 `tmp_preview/vpsprobe.sh` 硬编码 `VPS_PROBE_PORTS="443 39760 37087 21667 38185 42720"` | 37087/42720 已禁用 → 每日报告噪音（待办 #24 根因） |
| 部署脚本 | 仓库无 `deploy.sh`（仅 `.snapshot/20261126-085531/deploy.sh`） | 每次手工拼命令，且重启 x-ui 会掐断管理通道 |

---

## 3. 差异点对比表

| # | 差异点 | 现状 | 规格要求 | 结论 |
|---|---|---|---|---|
| D1 | 面板选型 | XX-UI 2.82.1 在跑，9 入站/28 client | Hiddify / Xboard | 沿用 XX-UI，不迁移 |
| D2 | N1 IPv6 通道 | 443 双栈监听，订阅只出域名一条 | 独立 `V6` 节点 | externalProxy 派生，零代码 |
| D3 | N3 备用通道 | 8443 有入站但只有 1 个自用 client | 每用户都绑 | 建号脚本批量加 client |
| D4 | N4 UDP 通道 | 8444 hysteria2 单端口 | 8443/UDP + 20000-30000 跳跃 | 保留 8444 作主端口，加段 NAT |
| D5 | 一订阅四节点 | 一 client 一 subId，订阅只出 1 节点 | 四节点同订阅 | 同 subId 写入四入站（能力已有） |
| D6 | Clash 组 | 单 `select` + `MATCH` | `url-test` + `GEOIP,CN,DIRECT` | 改 `subClashService.go:107-117` |
| D7 | 端口跳跃（服务端） | 无 NAT 规则，ufw 未放开段 | iptables REDIRECT + 持久化 | 新写，脚本 + 幂等 |
| D8 | 端口跳跃（订阅侧） | Clash/hy2 条目无 `ports`，链接无 `mport` | 客户端跳端口 | 小改两处 |
| D9 | 用户限速 | 机制在（policy level），生产未启用 | 100 Mbps/用户 | TCP 可开；HY2 不成立，改额度治理 |
| D10 | 额度/到期一致性 | 每 client 独立字段，聚合时到期不一致归零（`:93-95`） | 同用户四通道同额度同到期 | 建号脚本强一致 + 体检项 |
| D11 | 订阅吊销 | 改 ID 保留 20 个历史 ID | 泄漏即换、旧链失效 | 新增 `RotateSubID(purge)` + 接口 |
| D12 | 探针端口 | 硬编码含已禁用端口 | 只探活入站 | 面板下发端口列表给探针 |
| D13 | 换 IP 恢复 | 手工清单 7 处（文档 §九） | 10 分钟内恢复 | `scripts/sync-vps-ip.sh`（待办 #4） |
| D14 | 部署/回滚 | 无 `deploy.sh`，重启会断自己 ssh | 可回滚的一键部署 | 新建 `scripts/deploy.sh`（detached） |
| D15 | 订阅分流规则 | 无地理分流 | `GEOIP,CN,DIRECT` | 与 D6 一起做；`subRoutingRules` 只对 Happ 生效（`web/entity/entity.go:68`） |

---

## 4. 技术方案

### 4.1 通道映射（对应 D2/D3/D4/D5）

最终形态：

```
用户订阅（一个 subId，四个入站各一条 client）
  └─ proxy-groups
       ├─ 自动（url-test，interval 300，tolerance 50）
       │    ├─ V6      2605:52c0:1:ff8:8…:a885:443   ← 443 入站 externalProxy 派生
       │    ├─ V4-主   admin.xxuidm.taikon.top:443    ← inbound 15（SNI www.nvidia.com）
       │    ├─ V4-备   admin.xxuidm.taikon.top:8443   ← inbound 19（SNI www.icloud.com）
       │    └─ UDP-备  admin.xxuidm.taikon.top:8444 + ports 20000-30000  ← inbound 24
       └─ 节点选择（select：自动 / 四通道 / DIRECT）
  rules: GEOIP,CN,DIRECT → MATCH,节点选择
```

落地动作（全部在面板里，不改代码）：

1. 入站 15 的 `streamSettings.externalProxy` 增加一条：`{dest:"2605:52c0:1:ff8:18e6:b1ff:fec1:a885", port:443, forceTls:"same", remark:"V6"}`。Clash 侧会因 `subClashService.go:130-137` 生成 `server: 2605:…` 的独立节点；v2rayN 侧由 `subService.go:560-593` 逐条出链。
   > ⚠️ externalProxy 是**入站级**设置，对该入站所有 client 生效；若将来只想给部分用户 v6，需退回域名方案（Clash `ipv6:true` 已开，客户端本就 happy-eyeballs）。
2. 入站 19（8443）为每个用户补 client，`subId` 与 443 入站**完全相同**，`totalGB`/`expiryTime`/`limitIp` 与 443 入站严格一致。
3. 入站 24（8444）同上；`settings.clients[].auth` 为每用户独立密码（现有 9 条已是独立值）。
4. 入站 15 的 5 个历史 client 保持不动，新用户按四通道建。

### 4.2 订阅模板改造（对应 D6/D15）

**问题**：`subClashService.go:107-117` 写死一组 `select`，没有 url-test，也没有分流；多节点时用户必须手选，端口被封不会自动切。

**方案**：把硬编码改成「按需生成」——节点数 ≥2 时出 `自动`(url-test) + `节点选择`(select)，节点数 =1 时保持现有单组行为（兼容存量用户，不制造惊喜）。规则固定 `GEOIP,CN,DIRECT` + `MATCH,节点选择`，并加设置项 `subClashRules`（多行，覆盖默认串），仿 `GetSubJsonRules`（`web/service/setting.go:785`）。

伪代码：

```go
groups := []map[string]any{}
if len(proxyNames) > 2 { // 至少两个真实节点才算
    groups = append(groups, map[string]any{
        "name": "自动", "type": "url-test", "proxies": proxyNames[:len(proxyNames)-1],
        "url": "https://www.gstatic.com/generate_204", "interval": 300, "tolerance": 50,
    })
    groups = append(groups, map[string]any{"name": "节点选择", "type": "select",
        "proxies": append([]string{"自动"}, proxyNames...)})
} else {
    groups = append(groups, map[string]any{"name": "PROXY", "type": "select", "proxies": proxyNames})
}
rules := []string{"GEOIP,CN,DIRECT", "MATCH," + groups[len(groups)-1]["name"].(string)}
```

> ⚠️ 组名变更会让老用户的客户端规则引用失效。生产已有用户按 `PROXY` 配过自定义规则——所以 **`节点选择` 之外再保留一个名为 `PROXY` 的 select 组**，或在设置里给「兼容模式」开关。倾向：双组并存（`PROXY` 与 `节点选择` 内容一致），成本 4 行，零风险。

### 4.3 端口跳跃（对应 D7/D8）

**服务端**（无需 xray-core 支持端口范围）：

```bash
# 幂等新增（REDIRECT 到本机 8444 主端口）
iptables -t nat -C PREROUTING -p udp --dport 20000:30000 -j REDIRECT --to-ports 8444 2>/dev/null || \
iptables -t nat -A PREROUTING -p udp --dport 20000:30000 -j REDIRECT --to-ports 8444
ip6tables -t nat -C PREROUTING -p udp --dport 20000:30000 -j REDIRECT --to-ports 8444 2>/dev/null || \
ip6tables -t nat -A PREROUTING -p udp --dport 20000:30000 -j REDIRECT --to-ports 8444
ufw allow 20000:30000/udp
apt install -y iptables-persistent && netfilter-persistent save
```

> ⚠️ 生产 ufw 处于 active 且 INPUT DROP，`ufw allow 20000:30000/udp` 必须做，否则包在 REDIRECT 之前就被 INPUT 丢（REDIRECT 后目标端口变 8444，但 INPUT 规则匹配的是**重定向后**的端口？—— 实测口径：ufw 的 `allow 8444/udp` 已存在，理论上 REDIRECT 后命中 8444 规则即可；但保守做法是两段都放，成本 1 条命令）。
> ⚠️ `sysctl net.ipv4.ip_forward` 对 REDIRECT 非必需（REDIRECT 属本机入站重定向），不加也能通；若改用 DNAT 到别的地址才需要。

**订阅侧**（两处小改）：

| 文件 | 改动 |
|---|---|
| `sub/subService.go:974`（`genHysteriaLink`，端口拼接在 :1098） | 追加查询参数 `mport=20000-30000`，`port` 仍写主端口 |
| `sub/subClashService.go:258-265`（`buildHysteriaProxy`） | 追加 `proxy["ports"] = "20000-30000"`、`proxy["hop-interval"] = 10` |

范围值来源：新增设置项 `hy2HopPorts`（默认空=不输出），面板 Xray/入站页可填。**不做**入站模型加 `PortRange` 字段（工期最大、收益最小，D4 结论）。

### 4.4 用户模型与额度纪律（对应 D9/D10）

- **建号脚本** `scripts/mkuser.py`（本地跑，调面板 API）：一次在 443/8443/8444 三个入站建 client，**同一 subId**、同一 `totalGB`/`expiryTime`/`limitIp`/`SpeedLimit`；返回 `/sub/<subId>`、`/clash/<subId>` 两条链接。
- **额度**：默认 `totalGB=200GiB`、`expiryTime=now+30d`、`limitIp=2`、`SpeedLimit=12800`（=100 Mbps，仅 TCP 有效）。
- **30% 份额约束**（规格 §2.6）：面板没有「总额度」概念，用脚本取「所有在售套餐额度之和 × 30%」当硬上限，超限拒绝建号。
- **到期一致性**：`subClashService.go:93-95` 在四通道到期时间不一致时把 `expire` 归零（客户端显示不限时，但服务端仍各自禁用）——建号脚本必须保证一致性；体检项里加一条「同 subId 各 client 的 expiry/total 一致」。
- **限速对 HY2 无效**：`policy.levels` 是连接级，QUIC 不受控。hysteria 用户只靠额度 + `udpIdleTimeout`(60) 治理。

### 4.5 监控与故障响应（对应 D12/D13/D14）

规格 §6.1 的 `nc` 定性命令，面板已有更强的对应件，不需要再装探针：

| 规格动作 | 现成实现 |
|---|---|
| `nc -zv IP 443` | `web/service/nodemonitor.go:61` `probeInbound`（REALITY 真握手，不只是 TCP） |
| 区分「被墙/本地问题」 | `web/service/selfcheck.go:46` `RunSelfCheck`（本机监听 + ufw + 出口 IP） |
| 每日巡检 | `web/service/healthalert.go:101` `RunScheduledHealthCheck` |
| 家宽探针上报 | `web/service/vpsprobe.go:157` `judgeVPSProbe`（防抖 2 轮） |

要补的三件：

1. **探针端口动态化**（D12）：`selfcheck.go:50-63` 已有「启用入站 → 端口列表」逻辑，抽成 `buildProbePorts()`，由 `POST /panel/api/inbounds/vpsProbe` 下发；软路由 `vpsprobe.sh` 的 `PORTS` 改为读取下发值。消除 37087/42720 噪音（待办 #24）。
2. **换 IP SOP 脚本**（D13）：`scripts/sync-vps-ip.sh` 跑在软路由：DoH 拉 A/AAAA → 改 `/etc/v6relay.json` 3 个目标 + `/etc/hosts` 3 条 + `dhcp.@dnsmasq[0].address` 2 条 → 触发 wan up 与每日 04:00。
3. **部署脚本**（D14）：`scripts/deploy.sh`：校验架构 → 备份 `/usr/local/x-ui/x-ui` 与 `/etc/x-ui/XX-UI.db` → 替换 → `setsid nohup sh -c 'sleep 2; systemctl restart x-ui'` → `curl -sk https://127.0.0.1:2053/<面板路径>` 健康检查 → 失败自动回滚。
   > 重启会掐断 ssh（`ssh -p 12222` 走的是软路由 xray → 本机入站），必须 detached，见 `PROGRESS.md:70`。

---

## 5. 数据来源口径

1. **【已定】节点地址**：Clash 走 `externalProxy.dest` 或订阅请求 Host（`subClashService.go:130-137`）；v2rayN 链接走 `Listen` 判定（`subService.go:405-411`：`0.0.0.0/::/""` → 用订阅域名）。换 IP 只需改 Cloudflare + 软路由静态解析，用户零操作（PROGRESS 已验证）。
2. **【已定】订阅归属**：`clients[].subId`，历史值 `prevSubIds`（`subalias.go:74-114`）；四通道一致性靠建号脚本写同一个值。
3. **【已定】流量统计**：按 `email` 计（`xray/client_traffic.go`）；四通道 email **必须同名**才可能跨入站汇总展示（当前聚合在 `subClashService.go:77-97` 按 client 逐条累加，与 email 无关，但改成同名后报表更干净）。
4. **【待定】hy2 主端口**：保持 `8444`（现状，客户端已发出去的链接不动） vs 迁到 `8443/udp`（贴规格）。倾向保持 8444：8443/TCP 已被 REALITY 占用，同端口 TCP/UDP 分流虽然可行，但会让 ufw 规则语义变复杂，收益为零。

---

## 6. 影响面与风险

| # | 风险 | 说明 | 应对 |
|---|---|---|---|
| R1 | **中国方向 v4 可能仍黑洞** | 本机实测 `179.255.144.221:443` = `000`，无法判断是本地链路还是 IP 级封锁 | 阶段 0 用 3 个外部探针（check-host / 家宽 / 境外跳板）定性；若 v4 全断，N2 主通道失效 → 架构重心前移到 N1(v6) + N4(UDP)，订阅组顺序相应调整 |
| R2 | 一 subId 四 client 后，任一入站在面板被「禁用」 | `queryInboundsBySubId` 只查 `enable=1`（`subService.go:183`），入站一禁用 → 该通道静默消失，用户看不到任何报错 | 体检加「同 subId 命中入站数 < 预期」告警，接 TG |
| R3 | 四通道额度各自独立 | 用户在某通道跑满 200G 只禁该 client，另三通道仍可用 → 额度形同虚设 | 建号脚本之外的守卫：`disableInvalidClients` 后按 email 联动禁用（新增 10 行，在 `inbound.go:1844` 之后） |
| R4 | 端口跳跃放大攻击面 | 10001 个 UDP 端口对外，QUIC 握手无状态，易被扫描/放大利用 | 保留 salamander obfs（已支持）+ 只放行 `20000:30000`，其余端口 ufw 仍 DROP；观察 `ss -u` 包量 |
| R5 | Clash 组名变更破坏老用户自定义规则 | 存量用户可能在客户端里引用 `PROXY` | 双组并存（§4.2 的兼容模式） |
| R6 | 订阅模板改错 → 全员配置下发失败 | Clash YAML 结构错误会导致客户端整份拒收 | 改完先 `curl -H "Host: …" /clash/<测试 subId>` 比对 YAML；`ab e2e` / `go test ./sub/` 跑一遍（项目已有 `sub/subGuard_test.go`） |
| R7 | 重启 x-ui 掐断自身管理通道 | 已实测（`PROGRESS.md:70`） | 一律 `setsid nohup`；备用通道软路由 dropbear |
| R8 | 单核 1G 内存 | Xray 26.x + 面板已用 463 MB；端口跳跃 NAT 不占内存，但 TG 机器人 + 订阅并发尖峰可能 OOM | 部署脚本前 `free -m` 检查；`x-ui.service` 补 `LimitNOFILE=65535` 不补内存；观察 OOM 日志 |
| R9 | **不装 hiddify 的代价** | 规格 §3.2 的「原生 Hy2 + TG 自动开通」需自己拼装 | 已核：TG 建号 + 回发链接 + 订单支付都在（§2.3），缺口只是「按订单直接发订阅」一行胶水 |

---

## 7. 待确认问题清单

1. **【已定】面板沿用 XX-UI**，不装 Hiddify/Xboard。
2. **【已定】N4 主端口保持 8444**，跳跃段 `20000-30000`。
3. **【待定】Dmit 是否支持附加 IPv4**：决定 IP 级封锁后的恢复路径（换 IP vs 新购备机）。倾向：先问工单，拿到答案前按「换 IP + 同步脚本」准备。
4. **【待定】v4 真实可达性**（R1）：需要至少 3 个外部视角，本机移动家宽不可作准。
5. **【待定】是否给每用户开 100 Mbps 限速**：`SpeedLimit=12800` 会限制 TCP 通道峰值，对 GIA 体验有感知。倾向：先不开，只对异常用户手动设。
6. **【待定】订阅组名兼容**：`PROXY` 与 `节点选择` 双组并存（倾向） vs 只留 `节点选择`。
7. **【待定】探针脚本改造归属**：改软路由脚本（干净） vs 面板下发端口列表（彻底）。倾向：面板下发（§4.5-1），一次性解决待办 #24。
8. **【待定】是否给生产面板开只读账号**：`PROGRESS.md:162` 记的遗留项，接口级验收全靠手点。

---

## 8. 分阶段实施计划

> 总工期按「1 人 + AI 协作」估：**阶段 0-2 约 2.5 小时**（当天可完成四通道上线），阶段 3-4 约 1 天，阶段 5 可选。每阶段结束都有可执行验收命令，**没有运行证据不算完成**。

### 阶段 0：基线实测（30 min，只读，零风险）

- [ ] T0.1 v4/v6 双向可达性：境外 3 视角测 `179.255.144.221` / `[v6]` 的 `443`、`8443`、`8444(UDP)`
- [ ] T0.2 现状存档：`config.json`、`ufw status`、`iptables-save`、DB 快照 → `/root/baseline-20261126/`
- [ ] T0.3 确认 Cloudflare A/AAAA 灰云（已测：直连 IP，无 CF 段）
- [ ] T0.4 复述「N1 是否进订阅」的判定：v6 实测通 → 保留 V6 节点；不通 → 只保留域名节点

**验收**：三份文本（v4 可达表、v6 可达表、基线存档清单）。

### 阶段 1：订阅模板改造（1 h，改代码，可在本地验证）

- [ ] T1.1 `sub/subClashService.go:107-117` 改为动态组（url-test + 兼容 `PROXY`）
- [ ] T1.2 规则改 `GEOIP,CN,DIRECT` + `MATCH,<组名>`；加设置项 `subClashRules`（`web/service/setting.go` 默认值区 + getter）
- [ ] T1.3 `buildHysteriaProxy` 支持 `ports`/`hop-interval`（读 `hy2HopPorts` 设置）
- [ ] T1.4 `genHysteriaLink` 追加 `mport=`
- [ ] T1.5 单测：`sub/` 下新增 `subClashService_test.go` 覆盖「1 节点 = 旧结构」「3 节点 = url-test」两种形态

**验收**：`go test ./sub/ -count=1` 全绿；本地 `go build ./...` exit=0；用 `F:\summer\vs-code\XX-UI\tmp_preview` 库起面板，`curl /clash/<测试subId>` 贴 YAML。

### 阶段 2：四通道建号（40 min，生产写操作，需回滚点）

- [ ] T2.1 入站 15 加 externalProxy → V6 节点；面板「入站 → 15 → 流媒体/高级」里加，改前 `sqlite3 .backup`
- [ ] T2.2 建测试用户 `zz-test`：三入站同 subId（443/8443/8444）
- [ ] T2.3 `curl -H "Host: admin.xxuidm.taikon.top" https://127.0.0.1:2096/clash/<testSubId>` → 必须出现 **4 个 proxies**（V6/V4-主/V4-备/UDP-备）+ `自动`(url-test)
- [ ] T2.4 客户端实测：导入订阅 → url-test 自动选中可用节点 → `ufw deny 443/tcp` 后 5 分钟内切到 8443 → `deny 8443` 后切 UDP

**验收**：YAML 贴出来 + 客户端截图 + 切换前后出口 IP（`curl ifconfig.me`）。

### 阶段 3：端口跳跃（1 h，服务端写操作）

- [ ] T3.1 `iptables`/`ip6tables` REDIRECT + `ufw allow 20000:30000/udp` + `netfilter-persistent save`
- [ ] T3.2 设置 `hy2HopPorts=20000-30000`，重新下发订阅
- [ ] T3.3 验证：`nc -zvu 179.255.144.221 23456` 回执；客户端 hy2 连 `20000-30000` 任一口可通；Clash 日志显示端口轮换
- [ ] T3.4 写入 `scripts/portjump.sh`（增/删/查三动作，幂等），加入部署清单

**验收**：`iptables -t nat -S PREROUTING` 贴规则；`ss -ulnp | grep 8444` 仍是单端口（证明靠 NAT 不靠多监听）。

### 阶段 4：运营闭环（半天）

- [ ] T4.1 `scripts/mkuser.py`：四入站同 subId 建号 + 额度/到期/限速一致 + 30% 份额校验 + 输出两条订阅链接
- [ ] T4.2 到期/超额四通道联动禁用（`inbound.go:1844` 后加 email 级联动，约 10 行）
- [ ] T4.3 `scripts/deploy.sh`（detached 重启 + 健康检查 + 回滚）
- [ ] T4.4 `scripts/sync-vps-ip.sh`（软路由侧，DoH + 三处改写 + wan up/04:00）
- [ ] T4.5 探针端口下发（`buildProbePorts()` + `/panel/api/inbounds/vpsProbe`），软路由 `PORTS` 改为读下发值
- [ ] T4.6 `RotateSubID(purge bool)` + `POST /panel/api/inbounds/:id/resetSubId` + 前端按钮（D11）

**验收**：`python scripts/mkuser.py --dry-run` 输出计划；真实建一个测试号 → 面板列表出现 3 条同 subId → 订阅 4 节点；`systemctl status x-ui` active 且 `curl /dmus/` 200。

### 阶段 5（可选）：面板化端口跳跃与 UI

- [ ] T5.1 入站表单加「端口跳跃范围」输入（`web/html/form/inbound.html`）
- [ ] T5.2 后端存 settings 而非新模型，保存时调 `portjump.go` 应用/撤销规则
- [ ] T5.3 前端验收：`ab e2e`（项目已有 `ab.e2e.json`）+ `ab check` blocking=0

---

## 9. 验收清单（对照规格 §7，逐条可执行）

| # | 规格验收项 | 本方案命令/证据 | 通过标准 |
|---|---|---|---|
| 1 | `nc -zv IP 443` | 境外探针：`nc -zv 179.255.144.221 443` | open；若 close 且 ICMP 通 → R1 触发 |
| 2 | `nc -zv IP 8443` | 同上 8443 | open |
| 3 | `nc -zvu IP 8444` | `nc -zvu … 8444` + `nc -zvu … 25000` | 均为 open/无 ICMP port unreachable |
| 4 | v6 实测记录 | `curl -6 -k https://[2605:…]:8443/` | 非 000，记录 connect 时间 |
| 5 | 三 inbound 运行 | 面板入站页状态 / `sqlite3 … select id,port,enable` | 443/8443/8444 全 enable=1 |
| 6 | 禁 BT 生效 | 生产 `config.json` `routing.rules` 已有 `bittorrent → blocked` | 已通过（无需动作）；抽查 `blocked` 计数增长 |
| 7 | 测试用户四节点可见 | `/clash/<testSubId>` YAML `proxies` 长度 = 4 | 4 条，name 含 V6/V4-主/V4-备/UDP-备 |
| 8 | url-test 自动选 | 客户端「自动」组显示延迟，禁用首选后 5 分钟内切换 | 切换后 `curl ifconfig.me` 出口不变但链路仍通 |
| 9 | deny 443 后切 8443 | `ufw deny 443/tcp` → 客户端行为 | ≤5 分钟自动切；恢复 `ufw allow 443/tcp` |
| 10 | 再 deny 8443 → 切 UDP | 同上 | 切到 UDP-备 |
| 11 | 手动/TG 建号同表 | 面板用户表 + `tgbot` 建一个 | 同一 `inbounds.settings.clients` 结构下可见 |
| 12 | 限速与额度生效 | `sqlite3 … settings` 查 `level` 与 `totalGB`；跑 `speedtest` | TCP 通道 ≈100 Mbps 上限（如启用）；超额后 client `enable=false` |

---

## 10. 文件结构（改动清单）

| 文件 | 动作 | 一句话 |
|---|---|---|
| `sub/subClashService.go` | 改 | 动态 proxy-groups（url-test + 兼容 PROXY）、rules 可配、hy2 `ports` |
| `sub/subClashService_test.go` | 新增 | 组结构单测（1 节点/多节点两态） |
| `sub/subService.go` | 改 | `genHysteriaLink` 追加 `mport=` |
| `web/service/setting.go` | 改 | 新增 `subClashRules`、`hy2HopPorts` 默认值 + getter |
| `web/service/inbound.go` | 改 | 到期/超额按 email 联动禁用（D10/R3） |
| `web/service/subalias.go` | 改 | `RotateSubID(purge bool)`（D11） |
| `web/controller/inbound.go` | 改 | `POST /panel/api/inbounds/:id/resetSubId` |
| `web/service/selfcheck.go` | 改 | 抽 `buildProbePorts()`（D12） |
| `web/service/portjump.go` | 新增 | nft/iptables 端口段 REDIRECT 增删查 + 幂等（阶段 5） |
| `scripts/mkuser.py` | 新增 | 四入站同 subId 建号 + 份额校验 |
| `scripts/deploy.sh` | 新增 | detached 重启 + 健康检查 + 回滚 |
| `scripts/sync-vps-ip.sh` | 新增 | 换 IP 三处改写（跑在软路由） |
| `scripts/portjump.sh` | 新增 | 端口跳跃命令行（供 deploy 与人工） |
| `PROGRESS.md` / `隧道运维备忘.md` | 改 | 断点与运维手册同步 |

## 11. 依赖与顺序

```
阶段0（实测定性） ─┬─> 阶段2（四通道建号，依赖 externalProxy 与代码改动可选）
                   └─> 阶段1（订阅模板，可并行，纯本地）
阶段1 ──> 阶段2（要看到 url-test 必须先进代码）
阶段2 ──> 阶段3（先有 hy2 通道，再加跳跃）
阶段2/3 ──> 阶段4（运营闭环依赖四通道已跑通）
阶段5 独立（有 UI 需求再做）
```

不可并行点：`go build` 与「改同一批文件」不可同时进行（本仓无 git，靠 `.snapshot/<时间戳>/` 备份，单次 ≤5 文件）。

## 附录 A：关键文件与行号速查

| 内容 | 位置 |
|---|---|
| 订阅入口（Clash） | `sub/subController.go:109-110` 注册、`:213` `subClashs` |
| 跨入站聚合 | `sub/subService.go:175-196`（`queryInboundsBySubId`） |
| 组/规则硬编码 | `sub/subClashService.go:107-117` |
| hysteria2 条目 | `sub/subClashService.go:247-316` |
| externalProxy 扇出 | `sub/subClashService.go:130-167` |
| 到期/超额禁用 | `web/service/inbound.go:1810`、`:1844` |
| 限速 policy | `web/service/xray.go:281-332` |
| ufw 单端口放行 | `web/service/firewall.go:114`、`:160` |
| UDP 协议判定（3 份副本） | `web/service/firewall.go:96`、`web/service/inbound.go:4362`、`web/service/connfamily.go:86` |
| TG 建号回发 | `web/service/tgbot.go:1755`、`:1965-1978` |
| 订单/支付 | `web/service/shop.go:220`、`web/job/shop_reconcile_job.go:16` |
| 远程 API 鉴权 | `web/controller/remote.go:28-35`、`web/middleware/api_key.go:14-28` |
| 探针判定 | `web/service/vpsprobe.go:157` |
| 面板路径约定 | `install.sh:66-67` |

## 附录 C：POC 隔离实测（2026-11-26 15:54–15:58，全部通过）

生产 8 个在跑端口全程未动，POC 用新端口 + 独立 Xray 进程（`/etc/poc-xray.json`，`nohup` 启动，无 systemd，重启即消失）。

| 通道 | 端口 | 结果 | 证据 |
|---|---|---|---|
| V4-主 | `24443` vless+reality target `www.nvidia.com` | ✅ | socks 21081 → `curl api.ipify.org` = `179.255.144.221` |
| V4-备 | `24444` target `www.apple.com` | ✅ | socks 21082 → 同上 |
| V6 | `24445` listen `::`，客户端连 `2605:…:a885` | ✅ | socks 21083 → 同上（真 v6 字面量路径） |
| UDP | `24446` hysteria2 + salamander | ✅ | hysteria 客户端 socks 21100 → 同上 |
| 跳跃 | `30000-31000` → REDIRECT `24446` | ✅ | 客户端连 `127.0.0.1:30500` 仍通；`iptables -t nat -L OUTPUT/PREROUTING -v` 命中 1316 包 |
| 生产隔离 | 443/8443/8444/2087/21667/38185/39760 | ✅ | `ss -tuln` 全部仍在听；`systemctl is-active x-ui` = active |

**实测踩到的三条硬结论（写进正式阶段必看）**：

1. **`www.microsoft.com` 不能当 REALITY target**：客户端 `curl` 直接 rc=35（TLS 失败），换 `www.nvidia.com`/`www.apple.com` 立刻通。选 target 必须实测握手，不能按"大站"拍脑袋。
2. **Xray-core 没有 hysteria2 outbound**（`unknown config id: hysteria2`）：hy2 只能用 mihomo / hysteria 官方客户端验证，不能用 xray 二进制自测。POC 用 `/tmp/hysteria`（v2.8.0，github 可下）。
3. **Xray 26 移除了 `allowInsecure`**：TLS 客户端配置写 `allowInsecure: true` 会让**整份配置构建失败**（连累其它 outbound），改用正确 `serverName` 或 `pinnedPeerCertSha256`（string，非数组）。
4. Xray 自身警告：REALITY 监听非 443 端口、用 apple/icloud 作 target「可能被封 IP」——POC 阶段可接受，正式迁移必须回到 443 与实测可用的 target。

客户端样本已生成：[`poc-clash.yaml`](<.tmp-evidence/poc-clash.yaml>)（四节点 + `自动`(url-test) + `节点选择` + 兼容 `PROXY` + `GEOIP,CN,DIRECT` + hy2 `ports: 30000-31000`）。

## 附录 D：面板内正式接入（2026-11-26 16:10–16:22，生产零中断）

**前置备份**：`/root/backup-20261126-160934/`（DB 两份 + config.json + ufw + iptables v4/v6 + POC 配置），本地副本 `.tmp-evidence/backup/`。备份时点数：9 入站 / 28 client。

| 步骤 | 操作 | 证据 |
|---|---|---|
| 1 | 停掉 POC 独立实例，释放 24443-24446 | `pgrep -af poc-` = none |
| 2 | 用浏览器已登录会话（cookie `XX-UI`）调 `POST /dmus/panel/api/inbounds/add` × 4 | HTTP 200，`obj.id` = 28/29/30/31 |
| 3 | 入站热加载（**未重启 xray**，生产 6 个入站在跑的 TCP 端口全程未断） | `ss -tuln` 立刻出现 24443/24444/24445/24446 |
| 4 | 24445 加 `externalProxy.dest = IPv6 字面量` 使订阅输出真 v6 节点 | 订阅里 `server: 2605:52c0:1:ff8:18e6:b1ff:fec1:a885` |
| 5 | 四入站各写 1 个 client，`subId=d025fd8bc9119264` 全同 | SQL 聚合命中 4 个入站 |
| 6 | 五路出口实测（含跳跃端口） | V4主/V4备/V6/UDP/30500 全部 `rc=0`，出口均 `179.255.144.221` |

**新增实体**：入站 28 `POC-V4主-24443`、29 `POC-V4备-24444`、30 `POC-V6-24445`(带 externalProxy)、31 `POC-UDP-24446`(hysteria2+salamander)；测试 subId `d025fd8bc9119264`；跳跃段 `30000-31000` → REDIRECT `24446`。

**面板订阅当前仍输出旧结构**（单 `select` + `MATCH,PROXY`，hy2 无 `ports`）——因为 `sub/subClashService.go:107-117` 未改。人工补齐版见 [`.tmp-evidence/poc-clash-live.yaml`](<.tmp-evidence/poc-clash-live.yaml>)。

**回滚**：
- 只删新增：`sh /root/rollback-poc.sh`（逐个 `del/:id` 热删除 + 撤 NAT 规则，不动生产）
- 彻底回到 16:09：`cp /root/backup-20261126-160934/XX-UI.db /etc/x-ui/XX-UI.db && setsid nohup sh -c 'sleep 2; systemctl restart x-ui' &`（会断 3–5 秒）

## 附录 B：验证命令速查

```powershell
$S='C:\Users\Administrator\.ssh\dmit_vps.pem'
# 无面板密码时验证订阅（必须带 Host 头，否则 403）
ssh -i $S -p 12222 root@192.168.100.1 'curl -sk -H "Host: admin.xxuidm.taikon.top" \
  "https://127.0.0.1:2096/clash/<subId>" | head -60'
# 四通道命中入站数
ssh -i $S -p 12222 root@192.168.100.1 'sqlite3 /etc/x-ui/XX-UI.db "select id,port from inbounds where settings like ''%<subId>%'';"'
# 端口跳跃规则
ssh -i $S -p 12222 root@192.168.100.1 'iptables -t nat -S PREROUTING | grep 20000'
# 面板存活
ssh -i $S -p 12222 root@192.168.100.1 'systemctl is-active x-ui; curl -sk -o /dev/null -w "%{http_code}\n" https://127.0.0.1:2053/dmus/'
```
