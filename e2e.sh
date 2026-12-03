#!/usr/bin/env bash
# skills 端到端测试：add / update / sync（本地与远端），以及软链替换。
set -u

BIN="${BIN:-$(cd "$(dirname "$0")" && pwd)/bin/skills}"
WORK="${WORK:-$(mktemp -d /tmp/skills-e2e.XXXXXX)}"
# 固定宿主 module cache：下面会把 HOME 改到临时目录，否则 Go 会去新 HOME 重新下载依赖。
: "${GOMODCACHE:=$(go env GOMODCACHE)}"
export GOMODCACHE
export SKILLS_CACHE="$WORK/cache"
export HOME="$WORK/home"
UP="$WORK/up"
REPO="$WORK/repo"
FAILED=0

say() { printf '\n== %s\n' "$*"; }
fail() { printf 'FAIL: %s\n' "$*"; FAILED=1; }
ok() { printf 'ok: %s\n' "$*"; }

hash_file() {
	if command -v sha256sum >/dev/null 2>&1; then
		sha256sum "$1" | awk '{ print $1 }'
	else
		shasum -a 256 "$1" | awk '{ print $1 }'
	fi
}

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

skill() {
	mkdir -p "$1/skills/$2"
	printf -- '---\nname: %s\ndescription: %s\n---\n%s\n' "$2" "${3:-$2 skill}" "${4:-v1}" >"$1/skills/$2/SKILL.md"
}

gitinit() {
	(cd "$1" && git init -q -b main && git config user.email e2e@test.local && git config user.name e2e)
}

gitsave() {
	(cd "$1" && git add -A && git -c user.email=e2e@test.local -c user.name=e2e commit -qm "${2:-init}")
}

say "构建"
(cd "$(dirname "$0")" && GOCACHE="$WORK/gocache" GOTMPDIR="$WORK" go build -o "$BIN" .) || {
	echo "构建失败"
	exit 1
}

mkdir -p "$HOME/.config/skills" "$WORK"

say "1. 集合站 add：只写 lock，不安装、不存仓库副本"
skill "$UP/remote" remote "remote skill" r1
gitinit "$UP/remote"
gitsave "$UP/remote" r1
mkdir -p "$REPO/skills" "$REPO/config/skills"
gitinit "$REPO"
cat >"$WORK/index.json" <<EOF
{"version":1,"skills":[{"name":"remote","repo":"file://$UP/remote","ref":"main","path":"skills/remote"}]}
EOF
cat >"$REPO/config/skills/config.toml" <<EOF
[registry]
index = "file://$WORK/index.json"
EOF
expect 0 "$BIN" add remote --root "$REPO"
grep -q '"source": "registry"' "$REPO/skills.lock.json" || fail "lock 未标记 registry"
[ -e "$REPO/skills/remote" ] && fail "add 不应在仓库里存副本"
[ -e "$WORK/install1/remote" ] && fail "add 不应安装"

say "2. sync 把 registry 装成真实目录"
expect 0 "$BIN" sync --root "$REPO" --dir "$WORK/install1"
[ -f "$WORK/install1/remote/SKILL.md" ] || fail "sync 未安装 remote"
[ -L "$WORK/install1/remote" ] && fail "安装结果应是真实目录"
grep -q r1 "$WORK/install1/remote/SKILL.md" || fail "安装内容不对"

say "3. update 自动登记 builtin，sync 安装"
skill "$REPO" local "local skill"
expect 0 "$BIN" update --root "$REPO"
grep -q '"source": "builtin"' "$REPO/skills.lock.json" || fail "update 未登记 builtin"
expect 0 "$BIN" sync --root "$REPO" --dir "$WORK/install1"
[ -f "$WORK/install1/local/SKILL.md" ] || fail "sync 未安装 builtin"

say "4. update --check 有变化退出 1，--dry-run 不写文件"
skill "$REPO" another "another skill"
BEFORE=$(hash_file "$REPO/skills.lock.json")
expect 1 "$BIN" update --root "$REPO" --check
[ "$BEFORE" = "$(hash_file "$REPO/skills.lock.json")" ] || fail "--check 修改了 lock"
expect 0 "$BIN" update --root "$REPO" --dry-run
[ "$BEFORE" = "$(hash_file "$REPO/skills.lock.json")" ] || fail "--dry-run 修改了 lock"
expect 0 "$BIN" update --root "$REPO"
grep -q '"name": "another"' "$REPO/skills.lock.json" || fail "update 未登记 another"

say "5. vendor add + migrate：删除仓库副本，转 registry"
skill "$UP/vendor" vendor "vendor skill" v1
gitinit "$UP/vendor"
gitsave "$UP/vendor" v1
expect 0 "$BIN" add vendor --repo "file://$UP/vendor" --vendor --root "$REPO"
[ -d "$REPO/skills/vendor" ] || fail "vendor add 未写仓库副本"
expect 2 sh -c "'$BIN' update --root '$REPO' --migrate </dev/null"
[ -d "$REPO/skills/vendor" ] || fail "未确认时不应迁移"
expect 0 "$BIN" update --root "$REPO" --migrate --yes
[ -e "$REPO/skills/vendor" ] && fail "migrate 后仓库副本应删除"
grep -q '"name": "vendor"' "$REPO/skills.lock.json" || fail "migrate 删掉了 lock 条目"
grep -q '"source": "registry"' "$REPO/skills.lock.json" || fail "migrate 未标 registry"
expect 0 "$BIN" sync --root "$REPO" --dir "$WORK/install1"
[ -f "$WORK/install1/vendor/SKILL.md" ] || fail "migrate 后 sync 未安装 vendor"

say "6. 安装目录是整目录软链：删除软链，写真实目录"
ln -s "$REPO/skills" "$WORK/install-link"
expect 0 "$BIN" sync --root "$REPO" --dir "$WORK/install-link"
[ -L "$WORK/install-link" ] && fail "整目录软链应被删除"
[ -d "$WORK/install-link/local" ] || fail "软链替换后缺少 local"
[ -L "$WORK/install-link/local" ] && fail "managed 技能应是真实目录"

say "7. 单技能是软链：删除软链，写真实目录"
mkdir -p "$WORK/install-single"
ln -s "$REPO/skills/local" "$WORK/install-single/local"
expect 0 "$BIN" sync --root "$REPO" --dir "$WORK/install-single"
[ -L "$WORK/install-single/local" ] && fail "单技能软链应被删除"
[ -f "$WORK/install-single/local/SKILL.md" ] || fail "单技能未写入真实目录"

say "8. registry 跟上游更新，sync 部署新内容"
(cd "$UP/remote" && printf -- '---\nname: remote\ndescription: remote v2\n---\nr2\n' >skills/remote/SKILL.md && git add -A && git -c user.email=e2e@test.local -c user.name=e2e commit -qm r2)
expect 0 "$BIN" update --root "$REPO"
expect 0 "$BIN" sync --root "$REPO" --dir "$WORK/install1"
grep -q r2 "$WORK/install1/remote/SKILL.md" || fail "registry 未更新到 r2"
[ -d "$REPO/skills/remote" ] && fail "registry 不应写仓库副本"

say "9. sync --dry-run 不创建目录"
expect 0 "$BIN" sync --root "$REPO" --dir "$WORK/install-dry" --dry-run
[ -e "$WORK/install-dry" ] && fail "dry-run 创建了安装目录"
grep -q "将安装" "$WORK/out.txt" || fail "dry-run 未输出计划"

say "10. 消费端：从远端仓库 sync，无本地 clone"
gitsave "$REPO" "author snapshot"
cat >"$HOME/.config/skills/config.toml" <<EOF
[remote]
repo = "file://$REPO"
ref = "main"

[install]
dir = "$WORK/install2"
EOF
expect 0 "$BIN" sync
[ -f "$WORK/install2/remote/SKILL.md" ] || fail "消费端未安装 registry"
[ -f "$WORK/install2/local/SKILL.md" ] || fail "消费端未安装 builtin"
[ -f "$WORK/install2/another/SKILL.md" ] || fail "消费端未安装 another"
[ -e "$WORK/repo-clone" ] && fail "不应创建额外 clone"

say "11. 消费端 --from 覆盖配置"
expect 0 "$BIN" sync --from "file://$REPO" --ref main --dir "$WORK/install3"
[ -f "$WORK/install3/local/SKILL.md" ] || fail "--from 覆盖未生效"

say "12. 输出 JSON"
expect 0 "$BIN" sync --root "$REPO" --dir "$WORK/install1" --json
python3 - "$WORK/out.txt" <<'EOF' || fail "sync --json 不是合法 JSON"
import json,sys
d=json.load(open(sys.argv[1]))
assert d["mode"]=="local"
assert len(d["skills"])>0
EOF

say "13. sync 默认清理 lock 中已删除的技能"
expect 0 "$BIN" sync --root "$REPO" --dir "$WORK/install-prune"
[ -f "$WORK/install-prune/another/SKILL.md" ] || fail "初始未安装 another"
[ -f "$WORK/install-prune/.skills-manifest.json" ] || fail "未写入安装记录"
rm -rf "$REPO/skills/another"
expect 0 "$BIN" update --root "$REPO"
grep -q '"name": "another"' "$REPO/skills.lock.json" && fail "another 未从 lock 移除"
expect 0 "$BIN" sync --root "$REPO" --dir "$WORK/install-prune"
[ -e "$WORK/install-prune/another" ] && fail "默认未清理 another"
[ -f "$WORK/install-prune/remote/SKILL.md" ] || fail "清理误删 lock 内技能"
mkdir -p "$WORK/install-prune/handmade"
echo keep >"$WORK/install-prune/handmade/x"
expect 0 "$BIN" sync --root "$REPO" --dir "$WORK/install-prune"
[ -f "$WORK/install-prune/handmade/x" ] || fail "清理删除了非 manifest 目录"

say "14. --no-prune 保留 lock 外已装技能"
expect 0 "$BIN" sync --root "$REPO" --dir "$WORK/install-noprune"
[ -d "$WORK/install-noprune/local" ] || fail "初始未安装 local"
rm -rf "$REPO/skills/local"
expect 0 "$BIN" update --root "$REPO"
grep -q '"name": "local"' "$REPO/skills.lock.json" && fail "local 未从 lock 移除"
expect 0 "$BIN" sync --root "$REPO" --dir "$WORK/install-noprune" --no-prune
[ -d "$WORK/install-noprune/local" ] || fail "--no-prune 仍然删除了 local"

say "15. 没有安装记录的旧目录不做清理"
mkdir -p "$WORK/install-legacy/stranger"
expect 0 "$BIN" sync --root "$REPO" --dir "$WORK/install-legacy"
[ -d "$WORK/install-legacy/stranger" ] || fail "无记录时误删陌生目录"
[ -f "$WORK/install-legacy/remote/SKILL.md" ] || fail "legacy 目录未安装"

say "16. 删掉最后一个自建技能后 lock 清空"
mkdir -p "$WORK/last/skills/solo"
git init -q -b main "$WORK/last"
cat >"$WORK/last/skills/solo/SKILL.md" <<'SKILL'
---
name: solo
description: solo
---
v
SKILL
expect 0 "$BIN" update --root "$WORK/last"
grep -q '"name": "solo"' "$WORK/last/skills.lock.json" || fail "solo 未登记"
rm -rf "$WORK/last/skills/solo"
expect 0 "$BIN" update --root "$WORK/last"
grep -q '"name": "solo"' "$WORK/last/skills.lock.json" && fail "最后一个条目未从 lock 移除"
[ -f "$WORK/last/skills.lock.json" ] || fail "lock 文件被删除"

say "17. 空目录与无效 SKILL.md 不登记"
mkdir -p "$WORK/empty/skills/good" "$WORK/empty/skills/hollow"
git init -q -b main "$WORK/empty"
cat >"$WORK/empty/skills/good/SKILL.md" <<'SKILL'
---
name: good
description: good
---
v
SKILL
: >"$WORK/empty/skills/hollow/SKILL.md"
expect 0 "$BIN" update --root "$WORK/empty"
grep -q '"name": "good"' "$WORK/empty/skills.lock.json" || fail "有效技能未登记"
grep -q '"name": "hollow"' "$WORK/empty/skills.lock.json" && fail "空的 SKILL.md 被登记"
rm -f "$WORK/empty/skills/good/SKILL.md"
expect 0 "$BIN" update --root "$WORK/empty"
grep -q '"name": "good"' "$WORK/empty/skills.lock.json" && fail "删掉 SKILL.md 后条目未移除"

if [ "$FAILED" -ne 0 ]; then
	echo
	echo "有失败项"
	exit 1
fi
echo
echo "全部通过（工作目录 ${WORK}）"