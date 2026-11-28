#!/bin/bash
# 复现 t-05 验收：wiki CRUD + 反链 + 乐观锁 + 分区保护 + sources + Web，输出直接进 evidence。
# 用法：scripts/t05-accept.sh   （需要先在仓库根目录 go build -o /tmp/weave-bin ./cmd/weave）
set -u

BIN=${WEAVE_BIN:-/tmp/weave-bin}
EVD=${EVD:-/home/wxb24/tickets/t-05/evidence}
ADDR=127.0.0.1:18095
DATA=/tmp/wt5
LOG=$EVD/02-accept.txt
: > "$LOG"

say() { echo "### $*" | tee -a "$LOG"; }

rm -rf "$DATA"
mkdir -p "$DATA"
export WEAVE_DATA=$DATA

say "1. wiki write + git commit"
$BIN wiki write topics/nginx-502.md --file - <<'EOF' 2>&1 | tee -a "$LOG"
# nginx 502 排查

上游超时导致的 502，不是连接数问题。见 [[topics/nginx-timeouts|超时与重试]]。
EOF
git -C "$DATA/wiki" log --oneline | tee -a "$LOG"

say "2. 反链"
$BIN wiki write topics/nginx-timeouts.md --file - <<'EOF' 2>&1 | tee -a "$LOG"
# 超时与重试
EOF
$BIN wiki links topics/nginx-timeouts.md 2>&1 | tee -a "$LOG"

say "3. 乐观锁（错误 base_hash 必须 409）"
$BIN wiki read topics/nginx-502.md --json | tee -a "$LOG"
echo "x" | $BIN wiki write topics/nginx-502.md --file - --base-hash deadbeef 2>&1 | tee -a "$LOG"
echo "exit=${PIPESTATUS[1]}" | tee -a "$LOG"

say "4. 分区保护"
$BIN wiki write topics/nginx-502.md --file - <<'EOF' 2>&1 | tee -a "$LOG"
# nginx 502 排查
<!-- weave:auto:start -->
新内容
<!-- weave:auto:end -->

## 我的备注
人手写的内容
EOF
$BIN wiki write topics/nginx-502.md --file - --agent <<'EOF' 2>&1 | tee -a "$LOG"
# nginx 502 排查
<!-- weave:auto:start -->
改成别的内容
<!-- weave:auto:end -->
EOF
$BIN wiki read topics/nginx-502.md 2>&1 | tee -a "$LOG"

say "4b. agent 改 human 区（必须被拒）"
$BIN wiki write topics/nginx-502.md --file - --agent <<'EOF2' 2>&1 | tee -a "$LOG"
# nginx 502 排查
整页重写，连人写的那段一起换掉
EOF2
echo "exit=${PIPESTATUS[0]}" | tee -a "$LOG"
echo "--- grep 人手写的内容 ---" | tee -a "$LOG"
$BIN wiki read topics/nginx-502.md 2>&1 | rg "人手写的内容" | tee -a "$LOG"

say "5. sources 校验"
$BIN wiki write topics/with-sources.md --file - <<'EOF' 2>&1 | tee -a "$LOG"
<!-- weave:sources 44:120-160,51:88 -->
# 带来源的页面

结论见 [[topics/nginx-502]]。
EOF
$BIN wiki read topics/with-sources.md --json 2>&1 | tee -a "$LOG"

say "6. 派生缓存可重建"
python3 - <<'PY' | tee -a "$LOG"
import sqlite3
c = sqlite3.connect('/tmp/wt5/weave.db')
c.execute('DELETE FROM pages'); c.execute('DELETE FROM wiki_links'); c.execute('DELETE FROM pages_fts')
c.commit()
print('pages/wiki_links/pages_fts 已清空')
PY
$BIN wiki rebuild 2>&1 | tee -a "$LOG"
$BIN wiki links topics/nginx-502.md 2>&1 | tee -a "$LOG"

say "7. Web"
$BIN serve --addr "$ADDR" --token T --no-auth --data "$DATA" >/dev/null 2>&1 &
SRV=$!
sleep 1
curl -s "http://$ADDR/wiki" | sed -n '/<main>/,/<\/main>/p' | head -20 | tee -a "$LOG"
echo -n "GET /wiki/topics/nginx-502.md -> " | tee -a "$LOG"
curl -s -o /dev/null -w '%{http_code}\n' "http://$ADDR/wiki/topics/nginx-502.md" | tee -a "$LOG"
curl -s "http://$ADDR/wiki/topics/nginx-502.md" | grep -o '反链 backlinks\|<h2>sources</h2>\|href="/s/44"' | tee -a "$LOG"
kill $SRV 2>/dev/null
wait $SRV 2>/dev/null || true
exit 0
