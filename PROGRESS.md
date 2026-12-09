# XX-UI

3x-ui 修改版（面板 + Xray 多协议管理），Go 后端 + 内嵌 HTML 前端，单机可跑。远程 `github.com/xiasummer740/XX-UI`。
> 📦 历史归档：`PROGRESS-archive/archived-2026-11-19.md`。正文上限 120 行，**第 2 节每次收工整节覆盖重写**。


<!-- archive-pointer:v1 -->
> 📦 历史内容已归档到 `PROGRESS-archive/archived-2026-12-04.md`（1 节 / 8 行，归档于 2026-12-04）。
> 正文上限 120 行；第 2 节每次收工整节覆盖重写。

## 1. 项目构成

| 路径 | 是什么 |
|---|---|
| `web/service/` | 后端逻辑。`firewall.go` 管 ufw、`inbound.go` 管入站 CRUD、`vpsprobe.go` 判定家宽探针上报 |
| `web/html/` | **真页面**（embed 进二进制）；`client/` 是旧 React 前端，已不用 |
| `web/controller/` · `sub/` | Gin 路由与 handler · 订阅生成（Clash / 通用） |
| `database/model/` · `xray/` | GORM 模型 · Xray 配置生成与进程管理 |
| `install.sh` / `update.sh` | 部署脚本 |
| `隧道运维备忘.md` · `节点链接-新IP.txt` | 运维主文档（9 章）· IP 直连备用链接（写死 `179.255.144.221`） |

## 2. 当前断点（2026-12-09 21:45）｜已推送 `6201b256`、已部署上线（md5 `74bcc0ad…`），e2e 25/25 全过

**三处已对齐（12-09 21:32 实测）**

| 位置 | 版本 | 硬证据 |
|---|---|---|
| 本地 HEAD = `origin/main` | `6201b256` | 推送 `a60fb603..6201b256 main -> main`；`git status -sb` 无 ahead |
| 本地编译产物 | md5 `74bcc0ad0fc6baf875db2c9ff1dd5c50`，66,965,666 B | `GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "-s -w"` |
| 线上 `/usr/local/x-ui/x-ui` | **同一个 md5**，部署于 `2026-12-09 21:31:51` | 脚本输出 `md5=74bcc0ad…`、`version=2.82.1`、`active=active`、`panel=200` |

**坑（这次踩到）**：Go 把 commit hash 编进二进制，**md5 随提交变、不随代码变** —— 比对只能用同一 commit 的产物（本次先算出 `78379773…` 白比了一轮）。

**部署（12-09 21:31，脚本 `/root/deploy-x-ui-20261209.sh`）**：先备份再重启 —— `backup=x-ui-20261209-213151`（旧 md5 `adf73577…`）、`dbbak=XX-UI.db-20261209-213151`（82,100,224 B）；新功能 grep 全中：`vpsProbeStatus`=4、`firewallCleanupPlan`=3、`globalProbe`=31、`GEOIP,CN,DIRECT`=1、`lineCount`=2；`x-ui`(1720127)+`xray`(1720134) 双进程、443/39760/38185/2053/2096 全在监听。

**自证 + 验收（12-09）**：`go build ./...`=0、`go vet ./...`=0、`go test ./... -count=1` 全绿（`database/model` 0.341s、`sub` 0.401s、`web/job` 12.149s、`web/service` 11.362s，**fail 0**）；本机库副本实例（`XUI_DB_FOLDER=.e2e-tmp/db`、22000 端口）跑 `e2e.plan.json` **25/25 全过**：原 17 步验在线列常显 `11-29 16:09`，新增 8 步验 12-07 工具条 `入站体检`/`VPS 配置`/`通用操作` 都在、`入站体检` 弹窗能开能关（截图 `e2e-shots/01-online-column.png`、`02-inbounds-toolbar.png`）。控制台：本轮 playwright **0 条错误**；早一轮曾有 3 条（2 条浏览器扩展通道断开 + 1 条 `/favicon.ico` **404**，首页本无 `rel="icon"`），与页面代码无关。

**12-05 及之前交付的功能（现行二进制仍含这些改动）**

| 交付 | 线上硬证据 |
|---|---|
| 入站列表「在线」列常显上次在线时间（原来要悬停才弹浮层） | `web/html/component/aClientTable.html:35-52` 改 `a-popover`→`a-tooltip` + 常显 `span.last-online-short`；`web/html/inbounds.html:2034` 列宽 32→78、`:3577` 新增 `formatLastOnlineShort()`；本机 e2e **17/17 全过**（`e2e.plan.json`、`e2e-shots/01-online-column.png`）；线上 md5 `3d838a2233ba7161be67b6b74217ba06`，`grep -ac last-online-short`=1、`formatLastOnlineShort`=3、`panel/inbounds`=200 |
| 12-04 四项（默认 `limitIp=2`、IP限制列、回环登录不推 TG、2053 锁 IP） | 仍在线上：`grep -ac "IP限制"`=1、2053 白名单 9 条、`panel_http=200` |
| 探针告警 TG 推送默认关闭（老板 12-05 选 A） | `web/job/vps_probe_job.go:36-40` 加开关分支、`web/service/setting.go:660` 新增 `GetVPSProbeAlertEnabled()`（库无键即 false）；线上二进制 `grep -ac vpsProbeAlertEnable`=1；行为差分：把 `/etc/x-ui/vpsprobe.json` 的 `alerted` 清空、status 保持 `silent`、since 早超 180s → **等 75 秒（两个 job 周期）`alerted` 仍为空、日志零推送动作**（旧逻辑必推并写回 `alerted=silent`）；恢复办法 `insert settings vpsProbeAlertEnable=1` 后重启 |

**机制/坑（仍有效）**：`web/job/check_client_ip_job.go:426` 在 `DeviceLimit>0` 时按**全入站合并**计数、client 级 `limitIp` 被忽略，只有 `:470` 的 `DeviceLimit=0` 分支才回退每 client `limitIp` → 入站设备限制永远留 0，限额写 client `limitIp`；**坑**：面板「入站编辑」保存会按表单值整条覆盖 `device_limit`（#39）。
**探针假警报（12-05 结论）**：阈值 180s 是常量 `web/service/vpsprobe.go:52`（`defaultVPSProbeTimeout=180`），由 `web/job/vps_probe_job.go:30` 调 `CheckVPSProbeTimeout` 使用；而 VPS 上 `vpsprobe` 本就 inactive、crontab 无 probe → 探针没跑。老板选 A 关推送（`vpsProbeAlertEnable` 缺键即关）；恢复 = 写该键 + 重启 + 把家宽探针跑起来。`179.255.144.221` 是老板这台 Windows 走本 VPS 出口的 hairpin，客户端删 39760 节点即可（#38）。

**产物与备份**

| 类别 | 路径 |
|---|---|
| 源码/验收 | **12-05**：`web/html/component/aClientTable.html:35-52`、`web/html/inbounds.html:2034,3577`；快照 `.snapshot/20261205-230714/`、剧本 `e2e.plan.json`(17/17)、截图 `e2e-shots/01-online-column.png`。**12-09**：剧本扩到 25 步（新增 `e2e-shots/02-inbounds-toolbar.png`）、快照 `.snapshot/20261209-212603/`、部署脚本 `.deploy/deploy-x-ui-20261209.sh`。12-04：`web/assets/js/model/inbound.js:2108`、`web/html/modals/client_bulk_modal.html:196,256`、快照 `.snapshot/20261204-{020134,022715}/`、`e2e.ipcol.json`+`ab.e2e.json`(22/29) |
| 线上二进制与备份 | 现役 md5 `74bcc0ad…`（12-09 21:31 部署，见本节顶部）；**12-05 那版 `adf73577…` 已下线**、备份为 `/root/x-ui-backup/x-ui-20261209-213151`，更早 `3d838a22…`/`5aa75c83…` 在 `/root/x-ui-backup/x-ui-20261205-{232309,233432}`；库备份 `XX-UI.db-20261209-213151`（82.1 MB）、`XX-UI.db-20261205-233757`（81.3 MB）、`/root/vpsprobe.json.bak-20261205` |

**11-30 与 12-04 01:37–02:37 的完整过程、防火墙 5 道闸、ufw 正则坑、三轮改 2 明细** → 全原文在 `PROGRESS-archive/archived-2026-12-04.md`。

## 5. 待办

| # | 事项 | 状态 |
|---|---|---|
| 32 | **13 条历史 ufw 规则处置**：`42720/37087/21667/48220/56022/24443/24444/24445/24446(udp)/8443(tcp+udp)/2083` —— 等老板点名哪些废了，再逐条删 + 立刻验证服务没断（后端 plan/apply 已在本地 `d00bce64` 就绪，见 #34） | 待老板 |
| 38 | **在自己客户端删/禁用 39760 节点** —— 那台 Windows 走本 VPS 代理出口，在线 IP 里是自己 hairpin | 待老板 |
| 39 | **入站编辑页会整条覆盖 `device_limit`** —— 只改用户级 `limitIp`，图形界面设备限制永远留空/0 | 长期注意 |
| 40 | **不限流量账号配额**：实测 `totalGB=0` 共 6 个，5 个自用（443 家里专用443 已用 95.1G、2087 user-01、8444 公司用/手机自用、38185 专用），仅 8444 `261230` 像客户 | 待老板确认 |
| 43/44 | **面板 2053 锁 IP**：白名单 = `223.73.2.0/24`（家宽 v4）+ `2409:8a55:3920::/44`（移动 v6）+ 自家 hairpin。换网会打不开 → `ufw allow from <新IP> to any port 2053 proto tcp`，应急 `ufw allow 2053/tcp` 用完再删；另一条路是 SSH 隧道 `~/.ssh/panel-tunnel.ps1`（本地 2053 → 远端 127.0.0.1:2053），换网不必加白 | 长期注意 |
| 41 | **订单 #13（`tg7244789495`，100G/月，已 approved、BufPay 自动到账 11-15）在 5 个入站里都查不到该 client** —— 要么没开成、要么被删/改名 | 待查 |
| 34 | 防火墙清理的**面板按钮** —— 老板没要 UI，暂缓，只能走 API | 暂缓 |
| 30/31/25 | 用户侧：无痕窗口验证 + 关 Chrome `URnetwork`；`acct.tk7188.top` 手机流量验证；面板「体检」确认 8444 显示监听 | 待用户 |
| 1 | 换 IP 时同步改软路由静态解析（`/etc/hosts` 3 条 + `uci address` 2 条） | 换 IP 时必执行 |
| 3/4/5/7 | AAAA 自动同步（CF DDNS / `sync-vps-ip.sh`）· 光猫桥接 PPPoE 升真 PD 前缀（v6 段随之上锁，见 #43） | 待拍板/可选 |
| 15/18 | `/etc/vpsprobe-xray.json` REALITY 参数硬编码 6 份，节点变更须同步 · `passwall_vps6` 白名单靠 cron 每分钟补写 | 改节点时手工/观察 |
| 23/26 | 本地 TEST-HY(id 22) `del/22` 返 200 但删不掉；`client_traffics` 无 `sub_id` 列 | 未查明 |

## 6. 教训

全文见 `docs/archive/PROGRESS-lessons.md`。最贵的六条：

- **「TCP 端口能连」≠「用户能用」**：xray 挂了、REALITY 写错、入站停用，TCP 握手照样成功。验业务要走到「经 VPS 出网 + 比对出口 IP」；**UDP 没有 ESTABLISHED**，只能证明「该族在收包」，别凑成连接数。
- **重启生产进程可能掐断自己的管理通道**：先问「我这条通道是不是也过它」，`setsid nohup ... &` 脱离会话。
- **机房 IP 会被 Cloudflare 默认挑战**（`179.255.144.221` 是 DMIT LA）；**浏览器扩展带 `proxy` 权限可静默接管全部流量**，系统代理设置里看不出来。
- **命令输出的次要语法差异会让整套解析静默失效**：判据函数必须先用真实输出做单点验证；**PowerShell 传长 SQL/引号**用 `[Convert]::ToBase64String` → `base64 -d`。
- **二进制 size 相同 ≠ 没改动**：字符数一样时文件大小不变，**必须比 md5**；内嵌中文用 `grep -ac "中文"` 验（`strings` 提不出 UTF-8）。
- **文档与代码脱节比代码坏更贵**：12-07 的 `d00bce64` 提交后 2 天没推送、没部署、`PROGRESS.md` 也没写，等于整批功能悬空（本次就是发现这个）。

## 下次从哪接着做

**接续点 2026-12-09 21:45。** `6201b256` 已推送、已部署、e2e 25/25，**无半成品**；`.gitignore` 已补（1.7 GB 残留不再进 `git status`）；开工先跑下面这条。

**开工先验 30 秒**（期望：`active` / 线上 md5 = 本地 `74bcc0ad…` / `200` / 9 条 2053 白名单 / `vpsProbeStatus` 命中）：

```bash
ssh -i C:/Users/Administrator/.ssh/dmit_vps.pem -p 12222 root@192.168.100.1 \
 'systemctl is-active x-ui; md5sum /usr/local/x-ui/x-ui; stat -c %y /usr/local/x-ui/x-ui; curl -s -k -o /dev/null -w "%{http_code}\n" https://127.0.0.1:2053/dmus/; ufw status | grep -c "2053"; grep -ac "vpsProbeStatus" /usr/local/x-ui/x-ui'
```


| 老板说 | 我做什么 |
|---|---|
| 「这 13 条里 X/Y/Z 是废的」（#32） | 逐条 `ufw delete allow <spec>`，删完立刻 `systemctl is-active x-ui` + 端口探活 + `ufw status` 复查 |
| 「某用户改成 N 台」 | **只改 client 的 `limitIp`**；**绝不动入站「设备限制」**（#39 的坑） |

**近24h 列（12-09b 上线）**：客户行「流量」与「累计总流量」之间，数据源新表 `client_traffic_hourlies`（`email+hour_start` 唯一，traffic job 每 10 秒累加本轮增量，保留 8 天），接口 `POST /dmus/panel/api/inbounds/traffic24h`，口径 = 含当前小时在内的最近 24 个整点桶。**两个必知坑**：① 新库没有历史桶，上线头 24 小时该列偏小甚至全 `-`，不是 bug；② 「重置流量」只清 `client_traffics.up/down`、不清小时桶，所以重置后「近24h」会大于「流量」列当期值 —— 口径选择，别当数据错。
**下一个性价比最高的活：配额** —— `totalGB=0` 只有 6 个：443 `家里专用443`(95.1G)、2087 `user-01`、8444 `公司用`/`手机自用`/`261230`(1.1G·有到期)、38185 `专用`；前 5 个自用，设配额 = 把自己断网，只有 `261230` 像客户 → 等老板确认归属。真限速须 `tc`/`nftables`（3x-ui 无此能力）。

**编译部署（原样可粘，约 107 秒）**：

```powershell
cd F:\summer\vs-code\XX-UI
go build ./...; go run ./tmp_tplcheck                 # 须出 templates ok
$env:GOOS='linux'; $env:GOARCH='amd64'; $env:CGO_ENABLED='0'
go build -trimpath -ldflags "-s -w" -o .deploy/x-ui-linux-amd64 .
$S='C:\Users\Administrator\.ssh\dmit_vps.pem'
scp -i $S -P 12222 .deploy/x-ui-linux-amd64 root@192.168.100.1:/root/x-ui-new-20261209
ssh -i $S -p 12222 root@192.168.100.1 'sh /root/deploy-x-ui-20261209.sh'
```

**面板 API 登录**：口令在私有凭证仓库 `credentials-vault`，**明文不进本文件**（`~/.git-hooks` 的 pre-push 会拦，12-09 已被拦过一次）。做法：把登录表单存本机 `/root/.xui-login.txt`（两个字段：`username` 与密码），`curl -s -k -c /tmp/ck.txt -X POST 'https://127.0.0.1:2053/dmus/login' --data @/root/.xui-login.txt`，之后带 `-b /tmp/ck.txt` 调 `/dmus/panel/api/...`。

**已知遗留**：① `e2e.plan.json` 里的 `eval` 步骤 xnowopen 引擎不支持 —— 它先落一份 `e2e-shots/report.xnowopen.json`（8 过 9 败，**别当结论**），再自动回退 playwright 重跑；直接加 `--engine playwright` 省一轮。② 本机预览实例必须带 `XUI_DB_FOLDER=db`、`XUI_BIN_FOLDER=bin`、`XUI_LOG_FOLDER=log` 在 `.e2e-tmp` 下启动（否则抢 2053 被 SSH 隧道占住 bind 失败），且**一律用 `.deploy/start-hidden.ps1`（CreateNoWindow）启动**——12-09 本机一次性实测（测试 exe 已删，非可复验事实）：`Start-Process`（含 `-WindowStyle Hidden`/`-RedirectStandard*`）仍弹黑框，`wscript` 与 `-H windowsgui` 产物即刻退出（退出码/日志未留存，机制未核实）。测试 exe 验收完即删，不留能从桌面双击的位置。③ 本地 TEST-HY(id 22) `del/22` 返 200 删不掉（#23）。④ `192.129.210.52` xray `exit status 255` —— 用户说不需要，别再提。
