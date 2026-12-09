#!/bin/sh
# 2026-12-09b 部署：客户端行新增「近24h」列（小时桶累计）
#   - 新表 client_traffic_hourlies（AutoMigrate 首次启动自动建）
#   - 新接口 POST /panel/api/inbounds/traffic24h
#   - 前端内层客户表「流量」列后插入「近24h」列
# 影响面：重启期间 x-ui 与 xray 子进程同时退出，全部入站断连约 5-8 秒；失败自动回滚二进制与 DB
# 沿用 12-09 复审加固：EXIT trap 兜底拉起、前置校验、WAL/SHM 清理、is-active + 面板 200 双条件判据
set -e

NEW=/root/x-ui-new-20261209b
BIN=/usr/local/x-ui/x-ui
DB=/etc/x-ui/XX-UI.db
TS=$(date +%Y%m%d-%H%M%S)
BAK=/root/x-ui-backup/x-ui-$TS
DBBAK=/root/x-ui-backup/XX-UI.db-$TS

# 兜底：只在「已经停过服务」之后才动作，避免人工停服时被脚本顺手拉起
STOPPED=0
trap '_rc=$?; if [ "$_rc" -ne 0 ]; then echo "!! 脚本异常退出 rc=$_rc"; if [ "$STOPPED" = "1" ]; then [ -s "$BAK" ] && cp -f "$BAK" "$BIN"; rm -f "$DB-wal" "$DB-shm"; fi; systemctl start x-ui || true; sleep 4; echo "after-trap active=$(systemctl is-active x-ui)"; fi' EXIT

# 前置校验：新二进制与现有库都必须真实存在且非空，否则一步都别动
[ -s "$NEW" ] || { echo "!! $NEW 不存在或为空，中止（未停机）"; exit 1; }
[ -s "$DB" ] || { echo "!! $DB 不存在或为空，中止（未停机）"; exit 1; }

mkdir -p /root/x-ui-backup
cp -a "$BIN" "$BAK"
echo "backup=$BAK size=$(stat -c%s "$BAK") md5=$(md5sum "$BAK" | cut -d' ' -f1)"
echo "newmd5=$(md5sum "$NEW" | cut -d' ' -f1)"

systemctl stop x-ui
STOPPED=1
sleep 1

cp -a "$DB" "$DBBAK"
echo "dbbak=$DBBAK size=$(stat -c%s "$DBBAK")"

chmod +x "$NEW"
cp -f "$NEW" "$BIN"
chmod +x "$BIN"
systemctl start x-ui
sleep 6

PANEL=$(curl -s -o /dev/null -w "%{http_code}" --max-time 8 -k https://127.0.0.1:2053/dmus/ || echo 000)
if [ "$(systemctl is-active x-ui)" != "active" ] || [ "$PANEL" != "200" ]; then
  echo "!! 新版没起来（active=$(systemctl is-active x-ui) panel=$PANEL），自动回滚"
  systemctl stop x-ui || true
  cp -f "$BAK" "$BIN"
  cp -f "$DBBAK" "$DB"
  # WAL 模式下残留 -wal/-shm 会让回滚后的库读到半截数据
  rm -f "$DB-wal" "$DB-shm"
  chmod +x "$BIN"
  systemctl start x-ui
  sleep 5
  echo "rollback active=$(systemctl is-active x-ui) panel=$(curl -s -o /dev/null -w '%{http_code}' --max-time 8 -k https://127.0.0.1:2053/dmus/ || echo 000)"
  exit 1
fi

echo "active=$(systemctl is-active x-ui)"
echo "panel=$PANEL"
echo "version=$(/usr/local/x-ui/x-ui -v 2>&1 | head -1 || true)"
echo "md5=$(md5sum $BIN | cut -d' ' -f1)"
echo "--- 本次新功能是否进二进制（0 = 没进去，要查）---"
echo "traffic24hMap=$(grep -ac 'traffic24hMap' $BIN)"
echo "client_traffic_hourlies=$(grep -ac 'client_traffic_hourlies' $BIN)"
echo "traffic24h_route=$(grep -ac 'traffic24h' $BIN)"
echo "near24h_label=$(grep -ac '近24h' $BIN)"
echo "--- 上次改动仍在（回归）---"
echo "last-online-short=$(grep -ac 'last-online-short' $BIN)"
echo "vpsProbeStatus=$(grep -ac 'vpsProbeStatus' $BIN)"
echo "--- 新表是否自动建出来 ---"
if command -v sqlite3 >/dev/null 2>&1; then
  sqlite3 "$DB" "select name from sqlite_master where type='table' and name like '%hourly%';"
else
  echo "sqlite3 未安装，跳过建表检查"
fi
echo "--- 进程 ---"
ps -eo pid,ppid,comm | grep -E 'x-ui|xray' | grep -v grep || true
echo "--- 监听 ---"
ss -ltnp | grep -E ':(2053|2096|443|38185|39760)' | head -10 || echo "面板端口无监听"
echo "--- 最近日志 ---"
journalctl -u x-ui --since "-40s" --no-pager | tail -12 || true
