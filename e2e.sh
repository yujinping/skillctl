#!/usr/bin/env bash
# skillctl 端到端测试：用本地 file:// 仓库模拟上游，覆盖 status/check/update/merge/冲突。
set -u

BIN="${BIN:-$(cd "$(dirname "$0")" && pwd)/bin/skillctl}"
WORK="${WORK:-$(mktemp -d /tmp/skillctl-e2e.XXXXXX)}"
export SKILLCTL_CACHE="$WORK/cache"
UP="$WORK/up"
REPO="$WORK/repo"
REPO2="$WORK/repo2"
FAILED=0

say() { printf '\n== %s\n' "$*"; }
fail() { printf 'FAIL: %s\n' "$*"; FAILED=1; }
ok() { printf 'ok: %s\n' "$*"; }

# 期望退出码：expect <code> <cmd...>
expect() {
	local want="$1"
	shift
	"$@" >"$WORK/out.txt" 2>&1
	local got=$?
	if [ "$got" -ne "$want" ]; then
		fail "期望退出码 ${want}，实际 ${got}：$*"
		sed 's/^/    /' "$WORK/out.txt"
	else
		ok "退出码 ${got}：$*"
	fi
}

reset_upstream() {
	rm -rf "$UP" "$REPO" "$WORK/cache"
	mkdir -p "$UP/skills/demo" "$REPO/skills"
	(
		cd "$UP"
		git init -q -b main
		git config user.email e2e@test.local
		git config user.name e2e
		cat >skills/demo/SKILL.md <<'EOF'
---
name: demo
description: A demo skill for e2e.
---
# Demo
line one
EOF
		printf 'alpha\n' >skills/demo/extra.txt
		git add -A
		git commit -qm init
	)
	(cd "$REPO" && git init -q -b main)
	"$BIN" add demo --repo "file://$UP" --ref main --root "$REPO" >/dev/null || fail "add 失败"
}

say "构建"
(cd "$(dirname "$0")" && GOCACHE="$WORK/gocache" GOMODCACHE="$WORK/gomodcache" GOTMPDIR="$WORK" go build -o "$BIN" .) || {
	echo "构建失败"
	exit 1
}

say "1. add 后状态为 ok"
reset_upstream
expect 0 "$BIN" status --root "$REPO"
grep -q "demo.*ok" "$WORK/out.txt" || fail "status 未显示 ok"

say "2. 上游有新提交：status=update，check 退出 1"
(cd "$UP" && printf 'beta\n' >>skills/demo/extra.txt && git commit -qam v2)
expect 0 "$BIN" status --root "$REPO"
grep -q "update" "$WORK/out.txt" || fail "status 未显示 update"
expect 1 "$BIN" check --root "$REPO"

say "3. 干净工作区 update 直接替换"
expect 0 "$BIN" update --root "$REPO"
grep -q beta "$REPO/skills/demo/extra.txt" || fail "update 后缺少上游内容"
expect 0 "$BIN" check --root "$REPO"

say "4. 本地改动 + 上游改动：默认拒绝，--merge 合并"
printf 'line one local\n' >"$REPO/skills/demo/SKILL.md.tmp"
sed 's/^line one$/line one local/' "$REPO/skills/demo/SKILL.md" >"$REPO/skills/demo/SKILL.md.tmp"
mv "$REPO/skills/demo/SKILL.md.tmp" "$REPO/skills/demo/SKILL.md"
(cd "$UP" && printf 'gamma\n' >>skills/demo/extra.txt && git commit -qam v3)
expect 0 "$BIN" status --root "$REPO"
grep -q "+modified" "$WORK/out.txt" || fail "status 未显示 update+modified"
expect 1 "$BIN" update --root "$REPO"
grep -q "line one local" "$REPO/skills/demo/SKILL.md" || fail "拒绝时不应覆盖本地改动"
expect 0 "$BIN" update --root "$REPO" --merge
grep -q "line one local" "$REPO/skills/demo/SKILL.md" || fail "合并后本地改动丢失"
grep -q gamma "$REPO/skills/demo/extra.txt" || fail "合并后上游改动丢失"
grep -q "line one" "$REPO/skills/demo/SKILL.md" || fail "合并后基础内容丢失"

say "5. 冲突：update --merge 退出 1，写入冲突标记，lock 不更新"
sed 's/^alpha$/alpha local/' "$REPO/skills/demo/extra.txt" >"$WORK/e" && mv "$WORK/e" "$REPO/skills/demo/extra.txt"
(cd "$UP" && sed 's/^alpha$/alpha upstream/' skills/demo/extra.txt >"$WORK/e" && mv "$WORK/e" skills/demo/extra.txt && git commit -qam v4)
LOCK_BEFORE=$(shasum "$REPO/skills.lock.json" | cut -d' ' -f1)
expect 1 "$BIN" update --root "$REPO" --merge
grep -q '<<<<<<<' "$REPO/skills/demo/extra.txt" || fail "冲突未写入标记"
LOCK_AFTER=$(shasum "$REPO/skills.lock.json" | cut -d' ' -f1)
[ "$LOCK_BEFORE" = "$LOCK_AFTER" ] || fail "冲突时 lock 被修改"

say "6. --to 指定 tag、--dry-run 不改文件"
(cd "$UP" && git tag v9.9.9)
expect 0 "$BIN" update --root "$REPO" --to v9.9.9 --dry-run
grep -q "将更新" "$WORK/out.txt" || fail "dry-run 未给出计划"

say "7. add --existing 只登记现有目录"
rm -rf "$REPO2"
mkdir -p "$REPO2/skills/manual"
(cd "$REPO2" && git init -q -b main)
cat >"$REPO2/skills/manual/SKILL.md" <<'EOF'
---
name: manual
description: 手工维护的技能。
---
# manual
EOF
expect 0 "$BIN" add manual --repo "file://$UP" --ref main --path skills/demo --existing --root "$REPO2"
grep -q '"name": "manual"' "$REPO2/skills.lock.json" || fail "--existing 未写入 lock"
expect 0 "$BIN" verify --root "$REPO2"

say "8. verify 抓出 frontmatter 名称不一致"
sed 's/^name: manual$/name: other/' "$REPO2/skills/manual/SKILL.md" >"$WORK/e" && mv "$WORK/e" "$REPO2/skills/manual/SKILL.md"
expect 2 "$BIN" verify --root "$REPO2"

say "9. --json 输出可解析"
expect 0 "$BIN" status --root "$REPO" --json --offline
python3 - "$WORK/out.txt" <<'EOF' || fail "status --json 不是合法 JSON"
import json,sys
d=json.load(open(sys.argv[1]))
assert d["skills"][0]["name"]=="demo"
EOF

say "10. sync 建安装软链并调 dws 装官方技能"
cat >"$WORK/fakedws" <<'FAKE'
#!/bin/sh
[ "$1" = version ] && { echo "dws version v1.0.70"; exit 0; }
[ "$1" = skill ] && [ "$2" = setup ] || exit 1
while [ $# -gt 0 ]; do
	case "$1" in
	-s | --skill)
		shift
		mkdir -p "$HOME/.agents/skills/$1"
		printf -- "---\nname: %s\ndescription: fake dws skill.\n---\n" "$1" >"$HOME/.agents/skills/$1/SKILL.md"
		;;
	esac
	shift
done
FAKE
chmod +x "$WORK/fakedws"
cat >"$WORK/sync.toml" <<TOML
[install]
dir = "$WORK/home/.agents/skills"
link_all = true

[dws]
enabled = true
bin = "$WORK/fakedws"
min_version = "1.0.62"
mode = "multi"
target = "agents"
skills = ["fake-a", "fake-b"]
TOML
expect 0 env HOME="$WORK/home" "$BIN" sync --root "$REPO" --config "$WORK/sync.toml"
[ -f "$WORK/home/.agents/skills/fake-a/SKILL.md" ] || fail "sync 未调用 dws 装 fake-a"
[ -L "$WORK/home/.agents/skills/demo" ] || fail "sync 未给 demo 建软链"
grep -q "1 新建" "$WORK/out.txt" || fail "sync 未报告新建链接"
expect 0 env HOME="$WORK/home" "$BIN" sync --root "$REPO" --config "$WORK/sync.toml"
grep -q "0 新建, 0 修复, 1 已存在" "$WORK/out.txt" || fail "sync 不幂等"

say "11. 任意目录执行 sync（从安装目录反推仓库根）"
expect 0 sh -c "cd '$WORK' && HOME='$WORK/home' '$BIN' sync --dry-run"
grep -q "0 新建" "$WORK/out.txt" || fail "仓库外 sync 未识别已有安装"
grep -q "整目录软链" "$WORK/out.txt" && fail "迁移后的安装目录不应再是整目录软链"

say "12. version 输出正式版本号"
"$BIN" --version >"$WORK/out.txt" 2>&1 || fail "version 命令执行失败"
grep -Eq '^skillctl [0-9]+\.[0-9]+\.[0-9]+$' "$WORK/out.txt" ||
	fail "version 不是正式版本号：$(cat "$WORK/out.txt")"

say "13. commit 提交新增/删除并推送"
CR="$WORK/crepo"
CB="$WORK/cremote.git"
mkdir -p "$CR/skills/alpha"
git init -q --bare "$CB"
git --git-dir="$CB" symbolic-ref HEAD refs/heads/main
(
	cd "$CR"
	git init -q -b main
	git config user.email e2e@test.local
	git config user.name e2e
	git remote add origin "$CB"
	printf '{"version":1,"skills":[]}\n' >skills.lock.json
	cat >skills/alpha/SKILL.md <<'EOF'
---
name: alpha
description: alpha skill.
---
EOF
	git add -A
	git commit -qm init
	git push -qu origin main
)
mkdir -p "$CR/skills/beta"
cat >"$CR/skills/beta/SKILL.md" <<'EOF'
---
name: beta
description: beta skill.
---
EOF
rm -rf "$CR/skills/alpha"
expect 0 "$BIN" commit --root "$CR" --push --yes
[ -f "$CR/skills/beta/SKILL.md" ] || fail "commit 后 beta 不见了"
[ -e "$CR/skills/alpha" ] && fail "commit 后 alpha 应被删除"
git --git-dir="$CB" log --oneline | grep -q "同步本机技能变更" || fail "commit 未推送到远端"
[ -z "$(cd "$CR" && git status --porcelain)" ] || fail "commit 后工作区不干净"

say "14. 非交互环境 commit 需要 --yes"
mkdir -p "$CR/skills/gamma"
printf -- '---\nname: gamma\ndescription: gamma skill.\n---\n' >"$CR/skills/gamma/SKILL.md"
"$BIN" commit --root "$CR" </dev/null >"$WORK/out.txt" 2>&1
[ $? -eq 2 ] || fail "非交互 commit 应退出 2"
grep -q "未获得确认" "$WORK/out.txt" || fail "非交互 commit 未提示 --yes"

say "15. 只有未推送提交时，commit 提示并可 --push 推送"
rm -rf "$CR/skills/gamma"
(
	cd "$CR"
	echo "more" >>skills/beta/SKILL.md
	git commit -qam "manual tweak"
)
expect 0 "$BIN" commit --root "$CR"
grep -q "未推送" "$WORK/out.txt" || fail "commit 未提示未推送提交"
expect 0 "$BIN" commit --root "$CR" --push --yes
git --git-dir="$CB" log --oneline -1 | grep -q "manual tweak" || fail "未推送提交没有推上去"

say "16. sync 默认更新上游，且保留未纳入 git 的本地文件"
U2="$WORK/up3"
R2="$WORK/repo3"
mkdir -p "$U2/skills/foo" "$R2/skills"
(
	cd "$U2"
	git init -q -b main
	git config user.email e2e@test.local
	git config user.name e2e
	printf -- '---\nname: foo\ndescription: foo v1\n---\nv1\n' >skills/foo/SKILL.md
	git add -A
	git commit -qm v1
)
(cd "$R2" && git init -q -b main)
"$BIN" add foo --repo "file://$U2" --ref main --root "$R2" >/dev/null || fail "add foo 失败"
git -C "$R2" add -A
git -C "$R2" -c user.email=e2e@test.local -c user.name=e2e commit -qm init
printf 'keep me\n' >"$R2/skills/foo/local.md"
(
	cd "$U2"
	printf -- '---\nname: foo\ndescription: foo v2\n---\nv2\n' >skills/foo/SKILL.md
	printf 'new\n' >skills/foo/upstream-new.md
	git add -A
	git commit -qm v2
)
expect 0 env HOME="$WORK/home3" "$BIN" sync --root "$R2" --no-link --no-dws
grep -q "foo v2" "$R2/skills/foo/SKILL.md" || fail "sync 未更新到上游 v2"
[ -f "$R2/skills/foo/local.md" ] || fail "sync 删除了未纳入 git 的本地文件"
[ -f "$R2/skills/foo/upstream-new.md" ] || fail "sync 未带上上游新文件"
grep -q "上游更新: 1" "$WORK/out.txt" || fail "sync 未报告上游更新数量"

say "17. 远端有新提交时，commit --push 自动变基后推送"
# 另一处克隆往远端加一个不碰 skills/ 的提交，本地不 fetch，直接推送必然被拒。
git clone -q "$CB" "$WORK/other"
(
	cd "$WORK/other"
	git config user.email e2e@test.local
	git config user.name e2e
	mkdir -p config
	printf 'x = 1\n' >config/app.toml
	git add -A
	git commit -qm "remote: 改配置"
	git push -q origin main
)
printf 'more beta\n' >>"$CR/skills/beta/SKILL.md"
expect 0 "$BIN" commit --root "$CR" --push --yes
grep -q "自动变基" "$WORK/out.txt" || fail "commit --push 未自动变基"
git --git-dir="$CB" log --oneline | grep -q "同步本机技能变更" || fail "自动变基后未推送上去"
git --git-dir="$CB" log --oneline | grep -q "remote: 改配置" || fail "自动变基丢失了远端提交"
[ "$(git --git-dir="$CB" rev-parse HEAD^)" = "$(cd "$WORK/other" && git rev-parse HEAD)" ] ||
	fail "自动变基后历史不是线性的"
[ -z "$(cd "$CR" && git status --porcelain)" ] || fail "自动变基后工作区不干净"
[ -e "$CR/.git/rebase-merge" ] && fail "自动变基后仓库停在 rebase 中间态"

say "18. 自动变基遇到冲突：报错并中止变基，仓库不停在中间态"
(
	cd "$WORK/other"
	git pull -q --rebase origin main
	mkdir -p skills/beta
	printf -- '---\nname: beta\ndescription: beta from remote.\n---\n' >skills/beta/SKILL.md
	git add -A
	git commit -qm "remote: 改 beta"
	git push -q origin main
)
printf -- '---\nname: beta\ndescription: beta from local.\n---\n' >"$CR/skills/beta/SKILL.md"
expect 2 "$BIN" commit --root "$CR" --push --yes
grep -q "自动变基到上游有冲突，已中止变基" "$WORK/out.txt" || fail "变基冲突时未给出中止提示"
[ -e "$CR/.git/rebase-merge" ] && fail "变基冲突后仓库停在 rebase 中间态"
[ -z "$(cd "$CR" && git status --porcelain)" ] || fail "变基冲突后工作区不干净"
git --git-dir="$CB" log --oneline -1 | grep -q "remote: 改 beta" || fail "变基冲突时远端被改写"

say "19. 自动变基用 autostash 保住未提交的其他文件"
A="$WORK/asrepo"
B="$WORK/asremote.git"
mkdir -p "$A/skills/one"
git init -q --bare "$B"
git --git-dir="$B" symbolic-ref HEAD refs/heads/main
(
	cd "$A"
	git init -q -b main
	git config user.email e2e@test.local
	git config user.name e2e
	git remote add origin "$B"
	printf '{"version":1,"skills":[]}\n' >skills.lock.json
	printf 'notes\n' >notes.md
	printf -- '---\nname: one\ndescription: one skill.\n---\n' >skills/one/SKILL.md
	git add -A
	git commit -qm init
	git push -qu origin main
)
git clone -q "$B" "$WORK/asother"
(
	cd "$WORK/asother"
	git config user.email e2e@test.local
	git config user.name e2e
	printf 'x = 1\n' >config.toml
	git add -A
	git commit -qm "remote: 加配置"
	git push -q origin main
)
printf -- '---\nname: one\ndescription: one skill v2.\n---\n' >"$A/skills/one/SKILL.md"
printf 'dirty\n' >>"$A/notes.md"
expect 0 "$BIN" commit --root "$A" --push --yes
grep -q "自动变基" "$WORK/out.txt" || fail "autostash 场景未自动变基"
grep -q dirty "$A/notes.md" || fail "自动变基丢失了未提交的本地改动"
git --git-dir="$B" log --oneline -1 | grep -q "同步本机技能变更" || fail "autostash 场景未推送上去"

if [ "$FAILED" -ne 0 ]; then
	echo
	echo "有失败项"
	exit 1
fi
echo
echo "全部通过（工作目录 ${WORK}）"