#!/bin/sh
# 2026-12-05 部署：入站列表「在线」列常显上次在线时间（原来要悬停才弹，现已常显 MM-DD HH:mm）
# 影响面：重启期间 x-ui 与 xray 子进程同时退出，全部入站断连约 5-8 秒；失败自动回滚二进制与 DB
set -e

NEW=/root/x-ui-new-20261205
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
echo "md5=$(md5sum $BIN | cut -d' ' -f1)"
echo "--- 新前端是否进二进制 ---"
echo "last-online-short=$(grep -ac 'last-online-short' $BIN)"
echo "formatLastOnlineShort=$(grep -ac 'formatLastOnlineShort' $BIN)"
echo "IP限制=$(grep -ac 'IP限制' $BIN)"
ps -eo pid,ppid,comm | grep -E 'x-ui|xray' | grep -v grep || true
echo "--- 监听 ---"
ss -ltnp | grep -E ':(2053|2096|443|38185|39760)' | head -10 || echo "面板端口无监听"
echo "--- 面板探活 ---"
curl -s -o /dev/null -w "panel=%{http_code}\n" --max-time 8 -k https://127.0.0.1:2053/dmus/
echo "--- 最近日志 ---"
journalctl -u x-ui --since "-40s" --no-pager | tail -12 || true
