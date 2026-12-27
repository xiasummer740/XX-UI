# XX-UI

[中文](README.md)

Lightweight multi-protocol proxy management panel. Create nodes (VLESS / VMess / Trojan / Shadowsocks / Hysteria2 and more) from a web UI, with traffic stats, expiry management and one-click updates.

---

## Install (1 minute)

Run as root on your server — one command, fully automatic:

```bash
bash <(curl -Ls https://raw.githubusercontent.com/xiasummer740/XX-UI/main/install.sh) --quick
```

When it finishes, the terminal prints a box with three lines: **panel URL / username / password**. Write them down.

> Requires: Ubuntu 20.04+ / Debian 11+ / CentOS 8+ (Alma, Rocky, Fedora, Alpine, Arch also fine), RAM ≥512 MB, GitHub reachable. **No domain name needed.**

---

## After install

1. Open the URL the installer printed (looks like `https://1.2.3.4:54321/randompath`)
2. Log in with the printed credentials
3. Left menu → **Inbounds** → **Add Inbound** → pick protocol, set port → save
4. Click **Share** on that inbound and import the link into v2rayN / Shadowrocket / Clash

---

## Commands

```bash
x-ui            # management menu (start, stop, restart, reset password, SSL, firewall, IP limit)
x-ui update     # update panel to latest
```

If the terminal menu is still in English, refresh it once:

```bash
curl -fsSL -o /usr/bin/x-ui https://raw.githubusercontent.com/xiasummer740/XX-UI/main/x-ui.sh && chmod +x /usr/bin/x-ui
```

---

## FAQ

**Panel won't open** — open the panel port in your provider's security group (AWS, Alibaba Cloud, Tencent Cloud all need this), then check `x-ui status`.

**Forgot the password** — run `x-ui` and pick `6. 重置用户名和密码` (reset username and password).

**Port 80 already in use** — installation still works; the script falls back to a self-signed certificate, just click "proceed" in the browser. Want a real certificate? Free port 80 and reinstall.

---

## License

[GPL V3](LICENSE)
