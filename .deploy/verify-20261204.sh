#!/bin/sh
echo "=== 1. 入站嗅探与协议 ==="
python3 - <<"PY"
import json
d=json.load(open("/usr/local/x-ui/bin/config.json"))
for i in d["inbounds"]:
    sn=i.get("sniffing") or {}
    print("port=%s proto=%s sniff=%s dest=%s" % (i.get("port"), i.get("protocol"), sn.get("enabled"), sn.get("destOverride")))
PY
echo "=== 2. bittorrent 拦截规则 ==="
python3 - <<"PY"
import json
d=json.load(open("/usr/local/x-ui/bin/config.json"))
n=0
for r in d.get("routing",{}).get("rules",[]):
    if "bittorrent" in str(r):
        n+=1
        print("RULE", json.dumps(r, ensure_ascii=False))
print("rule_count=%d" % n)
PY
echo "=== 3. 清理旧备份 ==="
cd /usr/local/x-ui
echo "before_count=$(ls -1 x-ui.bak-* 2>/dev/null | wc -l)"
echo "before_size=$(du -ch x-ui.bak-* 2>/dev/null | tail -1 | cut -f1)"
ls -1t x-ui.bak-* 2>/dev/null | tail -n +3 | while read -r f; do rm -f "$f"; done
echo "after_count=$(ls -1 x-ui.bak-* 2>/dev/null | wc -l)"
echo "after_size=$(du -ch x-ui.bak-* 2>/dev/null | tail -1 | cut -f1)"
ls -1t x-ui.bak-* 2>/dev/null
echo "=== 4. 磁盘 ==="
df -h / | tail -1