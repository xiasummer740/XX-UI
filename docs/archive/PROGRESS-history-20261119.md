# PROGRESS 归档 · 2026-11-19「全球可达性」实现全文

> 从 PROGRESS.md 迁出（2026-11-21 01:25），内容为已部署完成的历史实现细节，正文只留摘要。

### 历史（2026-11-19 09:xx–11:00，已部署）：入站页「全球可达性」+ 本机自检

**做了什么**：入站页探针卡片加「🌐 全球可达性」按钮 + 独立展开区。展开后是 12 国网格（check-host 公开节点），一键「点击测试」从海外十几个国家 TCP 连 `公网IP:端口`；全绿 = 服务器活着、问题在中国方向（封锁）。配套顺手修了一个既有并发崩溃。

**改动（5 个文件）**：
| 文件 | 改动 |
|---|---|
| `web/html/inbounds.html` | probe-head 加按钮；`.probe-global` 区块（标题/时间/测试按钮/12 国网格/说明）；CSS；data `globalProbe/globalProbeOpen/globalProbeLoading`；methods `loadGlobalProbe/runGlobalProbe/toggleGlobalProbe/ccFlag`；computed `globalProbeTarget/globalProbeAgeText`（必须是 computed，写成 methods 模板会输出 `function 0 { [native code] }`） |
| `web/service/extprobe.go` | `GlobalReach*` 类型；`loadCheckHostNodes`（解析 `GET check-host.net/nodes/hosts` 的 `{"nodes":{name:{asn,ip,location:[cc,country,city]}}}`）；`pickGlobalNodes`（12 国优选）；`RunGlobalReachability`（`check-tcp` 带 `&node=` 指定 12 节点 + 轮询 `check-result`）；`GetGlobalReach` 缓存；`GlobalReachDefaultTarget`（publicIPv4 + 首个业务端口） |
| `web/controller/inbound.go` | 路由 `POST /panel/api/inbounds/globalProbe`；handler 支持 `host`（只收 IP 字面量，`net.ParseIP` 校验）、`port`、`refresh` |
| `web/service/client_ip_family.go` | **顺手修既有 bug**：`GetClientsIPFamily` 主 goroutine `range result` 与子 goroutine 写 `result[email]` 并发 → Go 1.26 下 `fatal error: concurrent map iteration and map write`（本地面板反复登录必崩）。改为先收集 items 再并发查 |
| `ab.e2e.json` | 新建（补第 5 节 #11 缺口） |

**验收证据（本机 `127.0.0.1:22080`）**：
- `go build ./...` exit=0；`go run ./tmp_tplcheck` → `templates ok`
- `go run ./tmp_preview/gcheck` → `179.255.144.221:443` 全球 **12/12 OPEN**（ca 38ms / us 58 / jp 116 / nl 131 / fr 149 / it 160 / de 161 / hk 176 / id 196 / sg 203 / vn 203 / in 260）
- `node tmp_preview/verify-global.mjs` → `rawTemplate:false / hasBtn:true / hasErr:0 / cells:12 / ok:12`
- `ab e2e` → **ok:true，16/16，blocking=0**
- 截图 `tmp_preview/global-probe.png`

**已部署生产（2026-11-19 09:31 / 10:00 两次）**：
- 交叉编译 `CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build` → 92,255,088 字节
- scp 到 `/usr/local/x-ui/x-ui.new` → `mv` 覆盖 → `systemctl restart x-ui`
- **实际部署路径与服务名与台账不符**：AGENTS.md 写 `目录 /opt/xx-ui`、`systemd 前缀 3xui`；实际是 `/usr/local/x-ui/x-ui`、`x-ui.service`（`ExecStart=/usr/local/x-ui/x-ui`，`WorkingDirectory=/usr/local/x-ui/`）。`/opt/xx-ui` 不存在。台账待修正。
- 备份：`/usr/local/x-ui/x-ui.bak-20261119-0930`（回滚：`cp -a` 回去 + `systemctl restart x-ui`）
- 生产验证：`x-ui` active（09:31:10），2053/2096 LISTEN，`https://127.0.0.1:2053/dmus/` → **200**，Host=admin.xxuidm.taikon.top → **200**；二进制含 `probe-global`×25 / `runGlobalProbe`×2 / `RunGlobalReachability`×4；`POST /dmus/panel/api/inbounds/globalProbe` 未登录 → 404（`checkAPIAuth` 未登录返回 404，证明路由已注册）；xray 进程存活未受影响。
- **未做**：生产面板登录后点一次「点击测试」的端到端确认（无生产登录凭据），需你从浏览器点一次。

**10:00 追加：判定结论条**（用户反馈「12 国全绿，没看到 IPv4 TCP 封锁提示」）
- 根因：全球可达性测「海外 → VPS」，全绿只证明服务器活着，**测不出中国方向**；中国方向靠家宽探针，而当时探针已失联 3 小时 → 面板没有中国方向的判定数据。
- 改动：`.probe-verdict` 判定条 + computed `globalVerdict`（交叉 globalProbe 与 vpsProbe：全绿+家宽ok=正常；全绿+blocked=端口级封锁；全绿+partial=定向阻断；全绿+silent=服务器没事但中国方向无数据；海外有红=服务器/端口问题）。未测试时显示灰色「尚未测试」，所以判定条**不带 v-if**。
- 验收：`ab e2e` **18/18，ok:true，blocking=0**；已交叉编译部署（备份 `x-ui.bak-20261119-1000`），生产二进制含 `probe-verdict`×7，面板 200。
- **探针失联待查**：软路由 `192.168.100.1` 可 ping，ssh 拒绝 publickey/password（缺凭据）；最后上报 11-19 06:47，此前 18:59 为 6/6 全通。

**11:00 追加：面板自主诊断 selfCheck**（用户要求「面板自己能做到的事」，不要用户上软路由）
- 新增 `web/service/selfcheck.go`：`POST /panel/api/inbounds/selfCheck` 四项全在面板进程内完成——① 本机端口监听（`portListening`）② 本机防火墙（ufw 未放行判定）③ VPS 反向 ping 家宽公网 IP（探针最后上报的 `Src`）④ VPS→国内公共 DNS 的 TCP 53 出口（223.5.5.5 / 119.29.29.29 / 114.114.114.114）。
- 前端：`runGlobalProbe`/`toggleGlobalProbe` 顺带跑 `loadSelfCheck`；`globalVerdict` 的 silent 分支融合自检——本机端口挂→「先修服务，不是封锁」；本机正常+家宽在线（VPS 能 ping 通）→「IPv4 TCP 封锁典型形态」；家宽 ping 不通→「家宽可能整体掉线/CGNAT」；判定条下加「🔍 本机自检」明细行。
- 边界：面板观测点只在 VPS 一侧，单向「中国→VPS」无法从面板自身测得，靠「家宽在线 + 本机正常 + 探针断」三者交叉反推。
- 验收：`ab e2e` **19/19，ok:true，blocking=0**；已交叉编译部署（备份 `x-ui.bak-20261119-1100`），生产二进制含 `selfCheck`×14、「本机自检」×3，未登录 POST selfCheck 404（路由已注册）。生产端到端仍缺登录态实测（无生产凭据）。

**坑**：
1. `#app.__vue__` 是 a-layout 组件实例，不是 new Vue 根实例；注入 data 要用 `__vue__.$root`。
2. check-host 两处格式不同：`nodes/hosts` 是 `{"nodes":{name:{asn,ip,location:[cc,country,city]}}}`；`check-tcp` create 响应里的 `nodes` 才是扁平数组 `[cc,country,city,ip,asn]`。别混。
3. ab 真实鼠标点 AntD `a-button` 不触发 Vue `@click`（坐标到了但事件吞掉），剧本改用 `eval` 调组件方法。
4. 本机 IPv4 是 `192.168.100.186`，`publicIPv4()` 取不到公网地址 → 本地默认目标报「取不到本机公网 IPv4」；验证真实数据必须给 API 传 `host=179.255.144.221`。

**遗留**：v2rayN 仍选中 CF 坏节点 `172.67.194.202:29015`，需手动切到 `38185`（REALITY）或直接关掉——系统代理 `ProxyEnable=0`，浏览器已走 PassWall，不依赖它。

