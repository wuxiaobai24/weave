#!/bin/bash
# 复现 t-06 验收：review open 采集 → comment/submit → reply/done → 状态机与重定位。
# 用法：scripts/t06-accept.sh   （需先在仓库根目录 go build -o /tmp/weave-bin-t06 ./cmd/weave）
set -u

BIN=${WEAVE_BIN:-/tmp/weave-bin-t06}
EVD=${EVD:-/home/wxb24/tickets/t-06/evidence}
LOG=$EVD/02-accept.txt
: > "$LOG"

say() { echo "### $*" | tee -a "$LOG"; }
run() { echo "\$ $*" | tee -a "$LOG"; "$@" 2>&1 | tee -a "$LOG"; echo "exit=${PIPESTATUS[0]}" | tee -a "$LOG"; }

rm -rf /tmp/rt6 /tmp/wt6 /tmp/rt6x /tmp/wt6x /tmp/rt6y /tmp/wt6y /tmp/rt6e /tmp/wt6e
mkdir -p /tmp/rt6 /tmp/wt6 /tmp/rt6x /tmp/wt6x /tmp/rt6y /tmp/wt6y /tmp/rt6e /tmp/wt6e

cd /tmp/rt6 && git init -q && git config user.email a@b && git config user.name t
echo "line1" > f.txt && git add . && git commit -qm init
echo "line2" >> f.txt

export WEAVE_DATA=/tmp/wt6
cd /home/wxb24/code/weave

say "1. 采集未提交改动"
$BIN review open --repo /tmp/rt6 --range HEAD..WORKTREE --json |
  tee "$EVD/03-open.json" > /dev/null
echo "\$ $BIN review open --repo /tmp/rt6 --range HEAD..WORKTREE --json" | tee -a "$LOG"
cat "$EVD/03-open.json" | tee -a "$LOG"
RV=$(python3 -c 'import json,sys;print(json.load(open(sys.argv[1]))["id"])' "$EVD/03-open.json")
echo "RV=$RV" | tee -a "$LOG"
say "2. 加批注并提交"
run $BIN review comment add "$RV" --path f.txt --line 2 --side new --disposition blocking --body "这里不要这样"
run $BIN review submit "$RV" --verdict request_changes --summary "改一下"
$BIN review show "$RV" --json | tee "$EVD/04-show-submitted.json" > /dev/null
echo "\$ $BIN review show $RV --json" | tee -a "$LOG"
cat "$EVD/04-show-submitted.json" | tee -a "$LOG"
run $BIN review show "$RV"

say "3. 逐条结清"
CID=$($BIN review show "$RV" --json | python3 -c 'import sys,json;print(json.load(sys.stdin)["comments"][0]["id"])')
run $BIN review reply "$RV" --comment "$CID" --status resolved --note "已改"
run $BIN review done "$RV"
run $BIN review show "$RV" --json

say "4. done 时还有 open comment 必须报错"
cd /tmp/rt6y && git init -q && git config user.email a@b && git config user.name t
echo "line1" > f.txt && git add . && git commit -qm init
echo "line2" >> f.txt
export WEAVE_DATA=/tmp/wt6y
cd /home/wxb24/code/weave
RV2=$($BIN review open --repo /tmp/rt6y --range HEAD..WORKTREE --json |
  python3 -c 'import sys,json;print(json.load(sys.stdin)["id"])')
run $BIN review comment add "$RV2" --path f.txt --line 2 --side new --disposition nit --body "小问题"
run $BIN review submit "$RV2" --verdict comment --summary "先看看"
run $BIN review done "$RV2"

say "5. 重开同一 range：升轮 + 批注按文本重定位"
export WEAVE_DATA=/tmp/wt6
echo "line3" >> /tmp/rt6/f.txt
run $BIN review open --repo /tmp/rt6 --range HEAD..WORKTREE
run $BIN review show "$RV"
printf 'zero\nline1\nline2\nline3\n' > /tmp/rt6/f.txt
run $BIN review open --repo /tmp/rt6 --range HEAD..WORKTREE
run $BIN review show "$RV"
git -C /tmp/rt6 checkout -q .
run $BIN review open --repo /tmp/rt6 --range HEAD..WORKTREE
run $BIN review show "$RV" --json

say "6. --out 导出 patch+批注"
run $BIN review show "$RV" --out
echo "\$ head -30 /tmp/wt6/cache/reviews/$RV.md" | tee -a "$LOG"
head -30 "/tmp/wt6/cache/reviews/$RV.md" 2>&1 | tee -a "$LOG"

say "7. ls 与参数校验"
run $BIN review ls
run $BIN review ls --status draft --json
run $BIN review comment add "$RV" --path nope.txt --line 1 --side new --disposition blocking --body x
run $BIN review comment add "$RV" --path f.txt --line 2 --side new --disposition praise --body x
run $BIN review submit "$RV" --verdict lgtm

say "8. commit 区间采集（重命名/删除/二进制）"
cd /tmp/rt6x && git init -q && git config user.email a@b && git config user.name t
printf 'a\nb\nc\n' > old.txt && printf 'gone1\ngone2\n' > del.txt && printf '\x00\x01b' > bin.dat
git add . && git commit -qm init
git mv old.txt new.txt && printf 'a\nB\nc\n' > new.txt && git rm -q del.txt && printf '\x00\x02b' > bin.dat
git add -A && git commit -qm second
export WEAVE_DATA=/tmp/wt6x
cd /home/wxb24/code/weave
run $BIN review open --repo /tmp/rt6x --range HEAD~1..HEAD
RV3=$($BIN review ls --json | python3 -c 'import sys,json;print(json.load(sys.stdin)[0]["id"])')
run $BIN review comment add "$RV3" --path new.txt --line 2 --side new --disposition suggested --body "B 大写不对"
run $BIN review comment add "$RV3" --path old.txt --line 2 --side old --disposition blocking --body "旧侧 b 被改成 B"
run $BIN review comment add "$RV3" --path del.txt --line 9 --side old --disposition nit --body "越界"
run $BIN review show "$RV3"

say "9. patch 超 2MB 截断"
cd /tmp/rt6x && git checkout -q -- . && python3 -c "
with open('big.txt','w') as f:
    for i in range(80000):
        f.write('line %d %s\n' % (i, 'x'*40))
" && git add big.txt
export WEAVE_DATA=/tmp/wt6x
cd /home/wxb24/code/weave
run $BIN review open --repo /tmp/rt6x --range HEAD..WORKTREE
$BIN review open --repo /tmp/rt6x --range HEAD..WORKTREE --json |
  python3 -c 'import sys,json;d=json.load(sys.stdin)["diff"];print(json.dumps({"files":d["files"],"bytes":d["bytes"],"patch_len":len(d["patch"]),"truncated":d["truncated"]},ensure_ascii=False))' |
  { echo "\$ $BIN review open ... --json | 只取截断相关字段"; cat; } | tee -a "$LOG"

echo "=== done: 转录 $LOG ==="
