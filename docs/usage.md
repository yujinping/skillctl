# 使用说明

`skillctl` 把本仓库`skills/` 下的技能当作**上游仓库的 vendor 副本**来管理：版本清单
`skills.lock.json` 随仓库入库，每个技能记录它来自哪个仓库、哪个目录、哪个 commit。
换一台机器 clone 后，`skillctl status` 就能告诉你哪些技能落后于上游、哪些被本地改过。

它解决的是 `npx skills update` 覆盖本地改动、版本锁只存在 `~/.agents/` 里的问题：

| | skillctl | npx skills（find-skills） |
| --- | --- | --- |
| 版本记录 | 仓库根 `skills.lock.json`，随代码走 | `~/.agents/.skill-lock.json`，换机丢失 |
| 版本粒度 | 上游 commit（tag 只用于展示） | 安装时间 + 目录哈希 |
| 本地改动 | 默认拒绝更新，`--merge` 三方合并 | 整包重装，直接覆盖 |
| 上游来源 | 任意 git remote（GitHub / Gitee / file://） | 限 skills.sh 生态 |
| 运行时 | 单个 Go 二进制 | Node.js |

目录怎么从零搭起来，见 [repo-setup.md](repo-setup.md)；本文件讲字段与命令细节。

## 目录约定

```
skills.lock.json          版本清单（入库）
skills/<name>/            技能工作区（入库，就是分发出去的副本）
```

- 技能目录固定为 `skills/<name>`，`name` 只允许小写字母、数字和连字符。
- lock 里的 `path` 是技能在**上游仓库**中的子目录，例如 handoff 是 `skills/handoff`。
- `~/.agents/skills` 通常是本仓库 `skills/` 的软链，`verify` 会检查这层关系。

## lock 格式

```json
{
  "version": 1,
  "skills": [
    {
      "name": "handoff",
      "repo": "https://github.com/yujinping/handoff.git",
      "ref": "main",
      "commit": "5c0fa1cc5207b0aa249a320bb227a764b500688c",
      "tag": "v0.2.5",
      "path": "skills/handoff",
      "tree_hash": "e15e...30c4",
      "vendored_at": "2026-11-29T05:30:19Z"
    }
  ]
}
```

- `commit` 是权威的 pin，必须是完整 40 位 SHA；`tag` 仅供人看。
- `tree_hash` 是**上游目录树**的确定性摘要（相对路径 + 可执行位 + 文件 SHA-256，排序遍历），
  不含 `.git`、`node_modules`、`.DS_Store`、`_user_meta.json`、`__pycache__` 等本机噪声。
- 工作区只要与这棵上游树不同，就算「本地有改动」——包括你合并上游后保留的自定义内容。
  锁里故意不存第二份 `local_hash`：状态要回答的问题是「相对 pinned 上游改过没有」。

## 命令

所有命令都支持 `--root DIR`（默认从当前目录向上找 `skills.lock.json` 或 `.git` + `skills/`）
和 `--json`。`status`/`check`/`verify` 只读，`update`/`add` 只改工作区，都不 commit、不 push。

### status

```bash
skillctl status            # 全部技能
skillctl status handoff    # 指定技能
skillctl status --offline  # 不访问远程，只看本地与本地 pin
```

列：`SKILL / PIN / UPSTREAM / STATE`。`STATE` 取值：

- `ok`：工作区与上游 pin 一致，上游也没有新提交。
- `update (+N)`：上游 ref 已前进 N 个提交。
- `modified`：工作区相对 pin 有本地改动。
- `update (+N) +modified`：两边都动了。
- `missing`：目录不存在。
- `error`：git 或网络错误（详细信息输出到 stderr）。

### check

```bash
skillctl check          # 有可用更新时退出 1
skillctl check --strict # 本地改动或目录缺失也退出 1
```

适合放进 pre-commit 或 CI：有更新就提醒，`--strict` 时把「漂移」也当失败。

退出码：`0` 正常；`1` 有更新（或 `--strict` 下有漂移）；`2` 参数/网络/仓库错误。

### update

```bash
skillctl update                  # 干净的直接替换
skillctl update --dry-run        # 只看计划
skillctl update --merge          # 本地有改动时做三方合并
skillctl update --to v0.2.5      # 本次更新到指定 ref / tag / commit
skillctl update handoff          # 只更新一个
```

规则：

1. 上游 ref 解析出的 commit 与 lock 相同：什么都不做。
2. 工作区等于 pin 的树：用新 commit 的 `path` 目录整体替换 `skills/<name>`。
3. 工作区有本地改动：默认拒绝（退出 1），加 `--merge` 才合并。
4. `--merge` 的三方合并：
   - base = 上游 pinned commit 的 `path` 目录；
   - ours = 当前工作区；
   - theirs = 上游新 commit 的 `path` 目录；
   - 在临时 git 仓库里提交三棵树再 `git merge`，把结果写回工作区。
5. 有冲突时**会**把带冲突标记的文件写回工作区（方便你直接编辑），但退出 1 且**不更新 lock**。
   手工解决后删掉标记，再跑一次 `skillctl update --merge`（此时工作区仍算 dirty，
   会以新 commit 为 base 重新合并；如果只是清理标记，也可以先 `status` 确认，等上游下次更新再合并）。

`--to` 只对本次调用生效，不改 lock 里的 `ref`。想长期跟 tag，用 `add --ref v0.2.5` 重新登记。

### add

```bash
# 从上游拉取 skills/handoff 到本仓库
skillctl add handoff --repo https://github.com/yujinping/handoff.git --ref main

# 上游目录不在 skills/<name>
skillctl add handoff --repo ... --path path/to/skill

# 只登记工作区里已有的目录，不覆盖
skillctl add handoff --repo ... --existing

# 跟踪 main，但把 pin 定在某个已有版本（本地基于旧版本改过时很有用）
skillctl add handoff --repo ... --ref main --commit v0.2.5 --existing --force

# 重新登记 / 改 ref
skillctl add handoff --repo ... --ref v0.2.5 --force            # 会重新下载覆盖目录
skillctl add handoff --repo ... --ref v0.2.5 --existing --force # 只改 pin，保留目录
```

`add` 会先验证上游目标目录存在 `SKILL.md`，再写 lock。`--existing` 用于接入已有目录：
目录保留原样，lock 记上游树哈希，因此之后 `status` 会显示 `modified`，直到上游版本被合并进来。

### sync

```bash
skillctl sync                     # 读仓库里的 config/skillctl/config.toml
skillctl sync --dry-run           # 只打印计划
skillctl sync --force             # 把 ~/.agents/skills 整目录软链迁移成真实目录
skillctl sync --no-dws            # 本次忽略 [dws] 段，全部按仓库副本链接
skillctl sync --commit --push     # 同步后把 skills/ 的变更提交并推送（需确认）
skillctl sync --no-update         # 不查上游，只补缺失 + 建链
skillctl sync --merge             # 上游更新且本地有改动时做三方合并
```

`sync` 负责把「已经 clone 下来的仓库」变成「这台机器上可用的技能安装」。不在仓库目录里也能执行：
当前目录向上找不到 `skills.lock.json` 时，会从 `~/.agents/skills`（整目录软链或逐技能软链）反推出仓库根。

1. 按 lock 把每个技能更新到 pin 版本（默认行为；`--no-update` 跳过，`--merge` 对本地改动做三方合并）。
   本地有未提交改动的技能会跳过并计数，不会覆盖；更新过的技能会写回 lock；
2. 按 `skills.lock.json` 补齐缺失的技能目录（用 pin 的 commit 做 `git archive`，不查上游、不改 lock）；
   本地已经删除（git 状态为 D）的技能视为主动下线：移出 lock，不复活；
3. 更新替换目录时，旧目录里「新版本中没有」的本地文件会被带过去——未纳入 git 的笔记、脚本不会被删；
4. 确保安装目录可用（默认 `~/.agents/skills`）；
5. 逐个技能建软链到仓库 `skills/<name>`，只建/修软链，不覆盖真实目录；
6. 交互终端里若有未提交变更，会问是否提交；提交后再问是否推送（非交互环境只提示）。

配置了 `[dws]` 段时，交给它管理的技能会先从安装目录摘掉，再由 `dws skill setup` 安装；
细节见 [dws.md](dws.md)。

配置文件固定在 `<root>/config/skillctl/config.toml`，随仓库入库：

```toml
[install]
dir = "~/.agents/skills"   # 安装根目录
link_all = true            # true: 链接 skills/ 下所有含 SKILL.md 的目录；false: 只链 lock 条目
```

新机器一条命令的流程：装 `skillctl` → `git clone` 仓库 → `skillctl sync`。

### commit

```bash
skillctl commit                  # 看清单 -> 确认 -> 提交
skillctl commit --push           # 提交后推送到当前分支的上游
skillctl commit --yes            # 非交互环境跳过确认
```

只处理 `skills/` 和 `skills.lock.json`，其他文件（README、配置等）列出来但不提交：

- 新增的技能目录 -> `git add`；
- 删除的技能目录 -> 提交删除，并把同名 lock 条目一起移除；
- 修改 -> 按技能汇总文件数。

提交消息固定为 `chore(skills): 同步本机技能变更（+N -M ~K）`，正文列出新增/删除/修改的技能名。

工作区没有变更、但有本地提交没推送时，`commit` 也会提示；`--push` 会直接推送这些提交。
推送被远端拒绝（别处先推了新提交）时，会自动 `git fetch` + 变基到上游后重推，最多 3 轮，
本地提交保持线性；变基有冲突会中止变基并报错，本地提交仍在，手动解决后再推。
认证失败、保护分支、hook 拒绝等与并线无关的失败不重试，原样报错。
有未完成的合并/变基或未解决的冲突时拒绝提交；非交互环境（stdin 读到 EOF）需要显式 `--yes`。

`sync` 结束时如果发现 `skills/` 有变更，会打印一行提示；`sync --commit` 等价于 sync 完立即执行一次 commit，
`--push` 一并推送。

### verify

```bash
skillctl verify
```

不联网的本地检查，逐项输出错误/警告：

- 目录存在、`SKILL.md` 存在；
- frontmatter 有 `name` 和 `description`，`name` 与 lock 一致，`description` 非空且不超过 1024 字符；
- `~/.agents/skills` 链到本仓库（或单个技能链到工作区）——仅警告；
- 工作区哈希与 pin 不一致——仅警告。

退出码：`0` 通过（可有警告）；`2` 有错误。

## 安装

从 [Releases](https://github.com/yujinping/skillctl/releases) 下载对应平台的二进制，或：

```bash
curl -fsSL https://raw.githubusercontent.com/yujinping/skillctl/main/install.sh | sh
# 默认安装到 ~/.local/bin，可用 BIN_DIR=/usr/local/bin 覆盖
```

有 Go 工具链时也可以：

```bash
go install github.com/yujinping/skillctl@latest
```

## 构建

```bash
make build          # -> bin/skillctl
make e2e            # 用本地 file:// 仓库跑完整场景
make install        # -> ~/.local/bin/skillctl（BIN_DIR 可覆盖）
make release        # -> dist/skillctl-{darwin,linux,windows}-{amd64,arm64}
```

纯标准库，无第三方依赖。版本号取自 git tag（`git describe --tags --abbrev=0`），构建时经 `-ldflags -X main.version=...` 注入；`main.go` 里的默认值需与 tag 同步，`go install` 用的就是它。`make release VERSION=0.1.3` 可临时覆盖。

## 镜像缓存

为减少重复拉取，每个上游仓库在缓存目录下保留一个 bare 镜像：

- 默认 `os.UserCacheDir()/skillctl/mirrors/<repo 哈希前 8 字节>.git`；
- 可用 `SKILLCTL_CACHE=/path` 覆盖（缓存写到 `/path/mirrors`）；
- 首次 `clone --bare --filter=blob:none`，服务端不支持过滤时回退普通 clone；
- 每次进程内每个仓库只 `fetch` 一次，拉全部分支与 tag；`git archive` 按需取 blob。

缓存删掉没关系，下次会重建。

## 已知限制

- `blob:none` 的按需取 blob 依赖上游允许过滤；不允许时回退整仓 clone，首次会慢一些。
- 三方合并依赖本机 `git`；冲突时写入的是 git 标准冲突标记。
- 软链接在 Windows 上需要开发者模式或管理员权限；技能目录一般不需要。
- `check` 需要网络；离线环境用 `status --offline` 只看本地。
- lock 只记录上游 commit，不记录「本仓库自己的提交历史」——提交信息仍由 git 负责。

## 典型流程

上游技能更新后：

```bash
skillctl status                 # 看到 update (+N)
skillctl update handoff --dry-run
skillctl update handoff         # 干净时直接替换
git diff skills/handoff         # 确认变化
git add skills/handoff skills.lock.json && git commit
```

本地改过技能、又想跟上上游：

```bash
skillctl update handoff --merge
# 有冲突：编辑 skills/handoff 下的文件，删掉 <<<<<<< ======= >>>>>>>
skillctl status                 # 仍显示 modified（本地改动被保留，符合预期）
git diff && git commit
```