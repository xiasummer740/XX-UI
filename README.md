# XX-UI

[English](README.en.md)

轻量级多协议代理管理面板，浏览器里点几下就能开节点（VLESS / VMess / Trojan / Shadowsocks / Hysteria2 等），带流量统计、到期管理、一键更新。

---

## 安装（1 分钟）

在服务器上以 root 运行，一条命令，全程不用管：

```bash
bash <(curl -Ls https://raw.githubusercontent.com/xiasummer740/XX-UI/main/install.sh) --quick
```

装完终端会打出一个方框，抄下三行：**面板地址 / 用户名 / 密码**。

> 系统要求：Ubuntu 20.04+ / Debian 11+ / CentOS 8+（Alma、Rocky、Fedora、Alpine、Arch 也行），内存 ≥512 MB，能访问 GitHub。**不需要域名。**

---

## 装完怎么用

1. 浏览器打开终端给的那个地址（形如 `https://1.2.3.4:54321/随机路径`）
2. 用终端给的账号密码登录
3. 点左边「入站列表」→ 右上角「添加入站」→ 选协议、填端口 → 保存
4. 找到这个入站，点「分享」，把链接导入 v2rayN / Shadowrocket / Clash

---

## 常用命令

```bash
x-ui            # 打开管理菜单（启动、停止、重启、重置密码、证书、防火墙、IP 限制都在里面）
x-ui update     # 更新面板到最新版
```

终端菜单脚本如果还是英文，拉一次就行：

```bash
curl -fsSL -o /usr/bin/x-ui https://raw.githubusercontent.com/xiasummer740/XX-UI/main/x-ui.sh && chmod +x /usr/bin/x-ui
```

---

## 常见问题

**浏览器打不开面板** — 去服务器商后台的安全组放行面板端口（阿里云、腾讯云、AWS 都要单独开）；再 `x-ui status` 看面板是否在跑。

**忘记密码** — 运行 `x-ui`，菜单选 `6. 重置用户名和密码`。

**80 端口被占用** — 不影响安装，脚本会自动改用自签证书，浏览器点「继续访问」即可；想要正式证书就把 80 端口腾出来重装。

---

## 许可证

[GPL V3](LICENSE)
