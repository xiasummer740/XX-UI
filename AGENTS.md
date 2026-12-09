# xx-ui — 3x-ui 定制面板（Go fork）

> 本文件由 dsh-brain/gen.mjs 从台账生成，勿手改；要改就改 dsh-brain/projects/xx-ui.json 后重新 gen。

## 身份
- 台账类型：自研
- 路径：`F:/summer/vs-code/XX-UI`
- 技术栈：go, docker
- 生产域名：admin.xxuidm.taikon.top

## 端口
- 本地开发段：`22000-22099`
- 生产端口（登记勿动）：2053, 2096, 443, 2087, 8443, 21667, 37087, 38185, 39760, 42720

## 部署
- 主机：DMIT 美西 VPS
- 进程管理：3xui
- 目录：/opt/xx-ui

## 关联
- 上游 depends_on：（无）
- 下游 who_uses：（无）

## 凭据
- 只记指针，不存值：（无）

## 边界（禁碰清单）
- 同目录树存在 3x-ui-official / XX-UI-clean 副本，改主副本前先确认，避免三份漂移
- xray 生产节点端口（见 prod_ports）只登记不改，动了会断所有订阅

## 自证（改完必须跑）
- 命令：`go build ./... && go vet ./...`
- 判据：退出码 0、`ℹ fail 0`、`ℹ tests` 和 `ℹ pass` 都不低于动前基线（**三个数都要记**，只记 fail 会漏掉「删测试」）

**改完必须跑，把三个数原样贴出来（复跑块）；红即停手，不许说做完。没跑 = 没做。**
- 这条命令是本项目自己在 `dsh-brain/registry/verify.tsv` 登记的；**要换命令就改那张表那一行，不用改 brain 的代码**。
- 细则见 `dsh-brain/WORKFLOW.md` 16.0。

## 前端验收（动了界面就必须做）
- 形态：3x-ui 面板（web/ 前端，Go 后端内嵌产物）；前端入口 `web/`
- 本机启动：`构建后由面板进程提供`
- 验收地址：以实际启动日志 / PROGRESS.md 为准

**硬规则（不许跳）**：
0. 验收只打本机实例（`127.0.0.1` / `localhost`）。项目若有生产环境，**禁止**把生产域名填进验收剧本——剧本会真的点名、填表、点按钮，等于直接操作线上。工具本身不校验目标地址，这条只能靠你守。
1. 改完任何前端（页面 / 组件 / 样式 / 交互）→ 在项目根跑 `node F:/summer/vs-code/dsh-brain/tools/e2e.mjs --plan <剧本文件>`，`ok:true` 才算完成。
2. 剧本文件放项目根，优先叫 `e2e.plan.json`；老项目可能是 `ab.e2e.json`，**两个都认，别改名**。两个都没有才 `node F:/summer/vs-code/dsh-brain/tools/e2e.mjs --init .` 生成（已有 `ab.e2e.json` 时 `--init` 会拒绝，直接 `--plan ab.e2e.json`）。改了页面结构或新增接口，同步更新剧本步骤。
3. 只动后端没动前端 → 至少 `node F:/summer/vs-code/dsh-brain/tools/browse.mjs <验收地址> --shot proof.png`，贴标题 + 状态码。
4. 回复里出现 `http` / `netfail` 条目，必须贴 URL + 状态码，不许只写「已验证」。
5. 浏览器只借桌面「AI浏览器」那一个窗口（tools 已封装 9223：自动连、没开自动起，跑完只关自己的标签页）；**不许另开浏览器**，确需隔离才加 `--isolated`。
