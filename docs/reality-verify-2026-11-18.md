# REALITY 节点连通性验证报告

> 验证时间：2026-11-18 02:10–02:30（Asia/Shanghai）
> 目标机：`179.255.144.221`（xonw-lax, DMIT 洛杉矶），x-ui 2.82.1，xray 25.x
> 验证执行者：从**家宽（软路由 192.168.100.1，出口 223.73.2.219）裸路径**发起，不经 PassWall 代理

---

## 1. 结论

**8 个入站、18 个客户端全部真实握手并出网成功。** 没有一个是坏的。

| 端口 | 备注名 | 客户端 | 出口 IP | 结果 |
|---|---|---|---|---|
| 443 | 家里专用443 | e9732721 | 179.255.144.221 | ✅ |
| 443 | 400G 271101 | 48b704fd | 179.255.144.221 | ✅ |
| 443 | 400G-271101 | 928599f6 | 179.255.144.221 | ✅ |
| 443 | 400G 271109 | 5b3590f2 | 179.255.144.221 | ✅ |
| 443 | 400G 271110 | e05593ab | 179.255.144.221 | ✅ |
| 443 | 261213 | 31a52171 | 179.255.144.221 | ✅ |
| 2087 | user-01 | 133f5093 | 179.255.144.221 | ✅ |
| 2087 | tg8878970622 | 0d1a5433（无 flow） | 179.255.144.221 | ✅ |
| 2087 | tg6657114694 | bad17df8（无 flow） | 179.255.144.221 | ✅ |
| 2087 | tg5853168292 | f0a6b007（无 flow） | 179.255.144.221 | ✅ |
| 2087 | tg5017334678 | dbf452bb（无 flow） | 179.255.144.221 | ✅ |
| 2087 | tg5930654118 | 3a94bff0（无 flow） | 179.255.144.221 | ✅ |
| 8443 | DM手机自用 | 479a6a0d | 179.255.144.221 | ✅ |
| 21667 | 自动 公司-21667 | beee9dff | 179.255.144.221 | ✅ |
| 37087 | Zzz Zzz | 4cd1a80d | 179.255.144.221 | ✅ |
| 38185 | XNOWPost | 70fbe842 | 179.255.144.221 | ✅ |
| 39760 | US05 100G | 9401a1d2 | 179.255.144.221 | ✅ |
| 42720 | 东妮 | ea439926 | 179.255.144.221 | ✅ |

`rc=0` + 出口 IP = 本机公网 IP，说明 **REALITY 握手成功 → VLESS 认证成功 → 出网成功**，不是"TCP 能连"这种弱验证。

---

## 2. 按「用户实际填的域名」再验一遍

用户节点全部填 `admin.xxuidm.taikon.top`（PROGRESS §4 已确认）。

```
解析: A=179.255.144.221  AAAA=2605:52c0:1:ff8:18e6:b1ff:fec1:a885
443   (家里专用443) → 出口 179.255.144.221 ✅
38185 (XNOWPost)   → 出口 179.255.144.221 ✅
2087  (user-01)    → 出口 179.255.144.221 ✅
```

## 3. 端口可达性（家宽裸路径，按域名）

| 端口 | 443 | 2087 | 8443 | 21667 | 37087 | 38185 | 39760 | 42720 |
|---|---|---|---|---|---|---|---|---|
| time_connect | 0.156s | 0.162s | 0.163s | 0.162s | 0.161s | 0.163s | 0.158s | 0.161s |

8/8 通，延迟一致，**没有端口级封锁的特征**（对比 `192.129.210.52` 那种 1.2–2.3s 的劣化）。

---

## 4. 今晚实际坏在哪（排查记录）

### 4.1 家庭网络侧：PassWall 的 haproxy 反复崩溃

- `logread`：`procd: Instance haproxy::instance1 s in a crash loop 6 crashes`
- 后果：LAN 客户端的 TCP 被 nft `tproxy to :1041`，xray 分流到 `1181`（haproxy）后无后端可用 → **所有走代理的网站打不开**
- 但节点本身、以及 `127.0.0.1:1070`（PassWall 本地 socks）一直是通的

### 4.2 PassWall 直连规则被写坏（本次排查中的一次误操作，已修复）

- 为让 `179.255.144.221` 直连，用了 `uci add_list`，把原本单行多值的 `option ip_list` 拼成了带引号的畸形值
- 后果：`nft` 加载 `passwall_shunt` 报 `syntax error, unexpected junk`，分流规则整体失效
- 处理：用 01:55:47 的干净备份恢复 `/etc/config/passwall`，再重启软路由（procd 全量重建 `/tmp/etc/passwall`），已完全恢复
- 正确写法（已验证可用）：
  ```sh
  uci set $'passwall.Direct.ip_list=geoip:private\ngeoip:cn\n179.255.144.221/32'
  uci commit passwall
  /usr/share/passwall/app.sh restart
  ```

### 4.3 DNS 分流（未完全解决，见待办）

- `nslookup www.google.com 127.0.0.1` → `2001::1` / `157.240.7.20`（污染值）
- 但 **经代理的 DoH 是好的**：`curl -x socks5h://127.0.0.1:1070 https://1.1.1.1/dns-query?name=www.google.com` → 返回真实 `142.251.x.x`
- 即：代理链路没问题，是 PassWall 内部 DNS（`chinadns-ng` → `127.0.0.1#15353` 的 xray DNS）没走代理导致解析失败后回退国内 DNS
- 用真实 IP 绕过 DNS 直测：`curl --resolve www.google.com:443:142.250.72.14` → **200**，证明链路通

### 4.4 xnowpost 用 38185 不通的根因（本机侧，与节点无关）

- 本机所有出站 TCP 被软路由 PassWall 抓走 → 经 VPS:443 隧道 → VPS 以 `direct` 回连 `179.255.144.221:38185`
- 服务端日志可见：`from 223.73.2.219 accepted tcp:179.255.144.221:38185 [inbound-443 >> direct]`
- 这条链路等于「VPS 自己连自己」，REALITY 对回环连接不应答（表现为 TLS 收到 EOF、socks 超时 20s）
- **同一节点从软路由裸路径连：0.16s 完成 TLS，出网正常** —— 节点无辜

---

## 5. 产物

| 文件 | 用途 |
|---|---|
| `tmp_preview/gen-batches.py` / `gen-batches2.py` | 从服务器配置生成分批验证脚本 |
| `tmp_preview/vb1.sh` … `vb6.sh` | 18 个客户端的验证脚本（软路由执行） |
| `tmp_preview/verify-domain.sh` | 按域名验证 443 / 38185 / 2087 |
| `tmp_preview/passwall-direct.sh` | 正确写入 Direct ip_list 的脚本（含备份） |

---

## 5.5 第二轮（2026-11-18 07:50–08:05）：找到并修掉「本机连不上」的真凶

用户早上反馈「节点测试还是 -1」。定位到根因和修复：

### 根因：`passwall_vps` 集合是空的

PassWall 的 nft `PSW_MANGLE` 链里有两条直连豁免：

```
ip daddr @passwall_lan  return
ip daddr @passwall_vps  counter packets 0 bytes 0 return   ← 计数恒为 0，集合空
```

`passwall_vps` 本应装「代理节点自己的 IP/Socket 地址」，由 `helper_dnsmasq.lua:365` 从节点配置的 `address` 字段生成。
但这套配置用的是 **haproxy 负载均衡模式**（`listen 1181 → 127.0.0.1:2082`），PassWall 眼里的节点地址是
`127.0.0.1`，于是**真实 VPS IP 从来没进过这个集合**，`/tmp/etc/passwall/acl/default/dnsmasq.conf` 里
`passwall_vps` 出现 0 次。

后果链条：

```
本机连 admin.xxuidm.taikon.top:38185
  → 匹配 nft tproxy，被塞进 PassWall 代理
  → 走 VPS:443 隧道出去
  → VPS 以 direct 回连 179.255.144.221:38185（源 IP = VPS 自己）
  → REALITY 对回环连接不应答 → TLS EOF → socks 20s 超时
```

**所以节点一直是好的，是「客户端连节点」这一步被自家代理劫持后绕成了自环。**

### 修复：把 VPS 真实 IP 补进 `passwall_vps`

```sh
nft add element inet passwall passwall_vps { 179.255.144.221 timeout 365d }
```

加完立刻生效（`PSW_MANGLE` 的 `return` 命中，流量走正常 NAT 真直连），不需要重启任何服务。

### 持久化（PassWall 重启/路由器重启后不丢）

- 脚本：`/etc/passwall-vps-direct.sh`（等 `inet passwall` 表就绪 → 检查 → 幂等添加，最多等 60s）
- 开机：`/etc/rc.local` 倒数第二行 `/etc/passwall-vps-direct.sh &`
- 兜底：`/etc/crontabs/root` 每分钟 `/etc/passwall-vps-direct.sh`（PassWall 单独重启时集合会重建）
- 已实测：`/usr/share/passwall/app.sh restart` 后集合里条目仍在

注意：`/usr/local/bin` 在这台 Kwrt 上不存在（squashfs 只读），脚本必须放 `/etc/`。

### 本机实测结果（用户截图里报 -1 的那 4 个）

| 节点 | 出口 IP | google generate_204 |
|---|---|---|
| 2087 · user-01（vision） | 179.255.144.221 | 204 |
| 2087 · tg8878970622（无 flow） | 179.255.144.221 | 204 |
| 38185 · XNOWPost | 179.255.144.221 | 204 |
| 443 · 家里专用443 | 179.255.144.221 | 204 |

同时：xnowpost 内置内核 `socks5h://127.0.0.1:1080` → 出口 `179.255.144.221`、HTTP 200，**最初的问题也一并解决**。

### 另一件事：v2rayN 当前选的不是这 4 个节点

`binConfigs/config.json` 里当前 outbound 是
`3xuiyxvmhk.taikon.top:29015`（vless+tcp+**tls**，无 flow，uuid `30cea3d4…`），
域名解析到 **Cloudflare**（172.67.194.202 / 104.21.52.37），实测握手失败、`HTTP=000`。
它跟 `179.255.144.221` 的 8 个 REALITY 入站不是同一套，测不通属另一件事，需要切回组内节点再测。

## 6. 待办

1. **PassWall 的 DNS 分流**：gfw 域名走的 `127.0.0.1#15353` 查询失败。方向：把 xray DNS 的 outbound 明确指向 proxy tag，或改 `dns_shunt=none` 让 dnsmasq 直转 DoH。**改前先 `uci export passwall` 备份。**
2. **haproxy crash loop**：procd 记录 6 次崩溃，本次重启后进程在跑（1181/1188 监听、后端 UP），但要观察是否复发；复发则看 `haproxy -db` 前台日志。
3. **xnowpost 本机用节点**：需让本机到 `179.255.144.221` 的流量真正不经 PassWall（nft 层 return），或让 PassWall 的 socks 监听 LAN（当前只监听 127.0.0.1:1070）。Direct shunt 规则只影响 xray 内部出站，不解决 tproxy 绕行。
4. 软路由内存只有 **490 MB**（可用 172 MB），批量跑 xray 客户端要分批（本次每批 ≤4 个）。
