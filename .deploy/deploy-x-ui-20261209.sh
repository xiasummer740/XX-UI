#!/bin/sh
# 2026-12-09 部署：本地 6201b256（含 12-07 积压改动：探针/防火墙清理/全局探测/Clash 分组/订单字段）
# 影响面：重启期间 x-ui 与 xray 子进程同时退出，全部入站断连约 5-8 秒；失败自动回滚二进制与 DB
# 2026-12-09 复审加固：EXIT trap 兜底拉起、前置校验、WAL/SHM 清理、is-active + 面板 200 双条件判据
set -e

NEW=/root/x-ui-new-20261209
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
echo "--- 新功能特征（12-07 积压改动是否进二进制）---"
echo "vpsProbeStatus=$(grep -ac 'vpsProbeStatus' $BIN)"
echo "firewallCleanupPlan=$(grep -ac 'firewallCleanupPlan' $BIN)"
echo "globalProbe=$(grep -ac 'globalProbe' $BIN)"
echo "buildClashGroups=$(grep -ac 'GEOIP,CN,DIRECT' $BIN)"
echo "lineCount=$(grep -ac 'lineCount' $BIN)"
echo "last-online-short=$(grep -ac 'last-online-short' $BIN)"
echo "IP限制=$(grep -ac 'IP限制' $BIN)"
echo "--- 进程 ---"
ps -eo pid,ppid,comm | grep -E 'x-ui|xray' | grep -v grep || true
echo "--- 监听 ---"
ss -ltnp | grep -E ':(2053|2096|443|38185|39760)' | head -10 || echo "面板端口无监听"
echo "--- 最近日志 ---"
journalctl -u x-ui --since "-40s" --no-pager | tail -12 || true
