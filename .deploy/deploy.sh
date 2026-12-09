#!/bin/sh
# 2026-11-30 部署：弹窗中文化 + 全球可达性异步 + 可达性面板补渲染 + 商家/P2 修复
# 影响面：重启期间 x-ui 与 xray 子进程同时退出，全部入站断连约 5-8 秒；失败自动回滚二进制与 DB
set -e

NEW=/root/x-ui-new-20261130
BIN=/usr/local/x-ui/x-ui
DB=/etc/x-ui/XX-UI.db
TS=$(date +%Y%m%d-%H%M%S)
BAK=/root/x-ui-backup/x-ui-$TS
DBBAK=/root/x-ui-backup/XX-UI.db-$TS

mkdir -p /root/x-ui-backup
cp -a "$BIN" "$BAK"
echo "backup=$BAK size=$(stat -c%s "$BAK")"

systemctl stop x-ui
sleep 1

cp -a "$DB" "$DBBAK"
echo "dbbak=$DBBAK size=$(stat -c%s "$DBBAK")"

chmod +x "$NEW"
cp -f "$NEW" "$BIN"
chmod +x "$BIN"
systemctl start x-ui
sleep 6

if [ "$(systemctl is-active x-ui)" != "active" ]; then
  echo "!! 新版启动失败，自动回滚"
  cp -f "$BAK" "$BIN"
  cp -f "$DBBAK" "$DB"
  chmod +x "$BIN"
  systemctl start x-ui
  sleep 4
  echo "rollback=$(systemctl is-active x-ui)"
  exit 1
fi

echo "active=$(systemctl is-active x-ui)"
echo "version=$(/usr/local/x-ui/x-ui -v 2>&1 | head -1)"
ps -eo pid,ppid,comm | grep -E 'x-ui|xray' | grep -v grep || true
echo "--- 监听 ---"
ss -ltnp | grep -E ':(2053|2096)' || echo "面板端口无监听"
echo "--- 面板探活 ---"
curl -s -o /dev/null -w "panel=%{http_code}\n" --max-time 8 -k https://127.0.0.1:2053/dmus/
echo "--- 最近日志 ---"
journalctl -u x-ui --since "-40s" --no-pager | tail -12 || true
