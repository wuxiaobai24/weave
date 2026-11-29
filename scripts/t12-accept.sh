#!/bin/bash
# 复现 t-12 验收：wiki 写入纪律（无 sources 强制 draft、Web 标记、lint --fix）。
# 用法：cd /home/wxb24/code/weave && go build -o weave ./cmd/weave && scripts/t12-accept.sh
#
# HOME 指向临时目录：index 从那里读会话，不碰本机真实会话。
# 库与 wiki 落在 /tmp/wt12，由 --data 指定，不碰 ~/.weave/weave.db。
set -u

BIN=${WEAVE_BIN:-./weave}
EVD=${EVD:-/home/wxb24/tickets/t-12/evidence}
LOG=$EVD/02-accept.txt
DATA=/tmp/wt12
FAKEHOME=/tmp/wt12-home
ADDR=127.0.0.1:18140
: > "$LOG"

say() { echo "### $*" | tee -a "$LOG"; }
run() { echo "\$ $*" | tee -a "$LOG"; "$@" 2>&1 | tee -a "$LOG"; echo "exit=${PIPESTATUS[0]}" | tee -a "$LOG"; }

rm -rf "$DATA" "$FAKEHOME"
mkdir -p "$FAKEHOME/.pi/agent/sessions/proj"
cat > "$FAKEHOME/.pi/agent/sessions/proj/s1.jsonl" <<'EOF'
{"type":"session","id":"t12-fixture","timestamp":"2026-01-01T00:00:00.000Z","cwd":"/proj"}
{"type":"message","timestamp":"2026-01-01T00:00:01.000Z","message":{"role":"user","content":[{"type":"text","text":"hi，这儿是一段真实会话，用来给 wiki 页面当来源"}]}}
EOF

export WEAVE_DATA=$DATA
export HOME=$FAKEHOME

say "0. 铺一库真实会话，供 --sources 校验"
run $BIN index --data "$DATA"
$BIN search "hi" --limit 1 --json --data "$DATA" | tee -a "$LOG"
SID=$($BIN search "hi" --limit 1 --json --data "$DATA" | python3 -c 'import sys,json;d=json.load(sys.stdin);print(d[0]["id"] if d else 1)')
echo "SID=$SID" | tee -a "$LOG"

say "1. 无 --sources → draft + stderr 警告"
printf "# 无源页\n随便写的结论\n" | $BIN wiki write topics/no-source.md --file - --data "$DATA" 2>&1 | tee -a "$LOG"
echo "exit=${PIPESTATUS[1]}" | tee -a "$LOG"
$BIN wiki read topics/no-source.md --json --data "$DATA" | python3 -c 'import sys,json;print("status="+json.load(sys.stdin)["status"])' | tee -a "$LOG"
echo "\$ 无来源的页面再写一次（已落库为 draft）" | tee -a "$LOG"
printf "# 无源页\n换个说法但还是没来源\n" | $BIN wiki write topics/no-source.md --file - --data "$DATA" 2>&1 | tee -a "$LOG"
$BIN wiki read topics/no-source.md --json --data "$DATA" | python3 -c 'import sys,json;print("status="+json.load(sys.stdin)["status"])' | tee -a "$LOG"

say "2. 合法 --sources → published"
printf "# 有源页\n结论\n\n见 [[topics/no-source]]。\n" | $BIN wiki write topics/with-source.md --file - --sources "$SID:0-1" --data "$DATA" 2>&1 | tee -a "$LOG"
echo "exit=${PIPESTATUS[1]}" | tee -a "$LOG"
$BIN wiki read topics/with-source.md --json --data "$DATA" | python3 -c 'import sys,json;d=json.load(sys.stdin);print("status="+d["status"],"sources="+str(d["sources"]))' | tee -a "$LOG"

say "3. 坏 sources → draft + broken-source"
printf "# 坏源\n" | $BIN wiki write topics/bad.md --file - --sources "99999:1" --data "$DATA" 2>&1 | tee -a "$LOG"
echo "exit=${PIPESTATUS[1]}" | tee -a "$LOG"
$BIN wiki read topics/bad.md --json --data "$DATA" | python3 -c 'import sys,json;d=json.load(sys.stdin);print("status="+d["status"],"broken="+str(d["broken_sources"]))' | tee -a "$LOG"

say "4. --force-publish 显式绕过：published 且只留一条警告"
printf "# 强发页\n" | $BIN wiki write topics/forced.md --file - --force-publish --data "$DATA" 2>&1 | tee -a "$LOG"
echo "exit=${PIPESTATUS[1]}" | tee -a "$LOG"
$BIN wiki read topics/forced.md --json --data "$DATA" | python3 -c 'import sys,json;print("status="+json.load(sys.stdin)["status"])' | tee -a "$LOG"

say "5. lint（不带 --fix）只报告，不改库"
run $BIN wiki lint --data "$DATA"
run $BIN wiki ls --data "$DATA"

say "6. lint --fix 把存量的无来源 published 降级"
run $BIN wiki lint --fix --data "$DATA"
$BIN wiki read topics/forced.md --json --data "$DATA" | python3 -c 'import sys,json;print("forced status="+json.load(sys.stdin)["status"])' | tee -a "$LOG"
run $BIN wiki ls --data "$DATA"

say "7. Web 标记"
printf "# 草稿引用页\n没标注来源，但引用了 [[topics/with-source]]。\n" |
  $BIN wiki write topics/draft-ref.md --file - --data "$DATA" 2>&1 | tee -a "$LOG"
$BIN serve --addr $ADDR --token T --no-auth --data "$DATA" >>"$LOG" 2>&1 &
SRV=$!
sleep 1.5
echo "\$ curl -s $ADDR/wiki | grep -c 未验证" | tee -a "$LOG"
curl -s "$ADDR/wiki" | grep -c "未验证" | tee -a "$LOG"
echo "\$ curl -s $ADDR/wiki | grep -o '未验证</span>' 的上下文" | tee -a "$LOG"
curl -s "$ADDR/wiki" | grep -o '.\{40\}未验证</span>' | tee -a "$LOG"
echo "\$ curl -s $ADDR/wiki/topics/no-source.md 顶部状态行与提示" | tee -a "$LOG"
curl -s "$ADDR/wiki/topics/no-source.md" | grep -E '<p class="(muted|unverified)"' | tee -a "$LOG"
echo "\$ curl -s $ADDR/wiki/topics/with-source.md 顶部状态行" | tee -a "$LOG"
curl -s "$ADDR/wiki/topics/with-source.md" | grep -E '<p class="(muted|unverified)"' | tee -a "$LOG"
echo "\$ curl -s $ADDR/wiki/topics/with-source.md 反链区块（指向 draft 页灰显）" | tee -a "$LOG"
curl -s "$ADDR/wiki/topics/with-source.md" | sed -n '/id="backlinks"/,/<\/section>/p' | tee -a "$LOG"
kill $SRV 2>/dev/null
wait $SRV 2>/dev/null
echo "serve 已停" | tee -a "$LOG"
