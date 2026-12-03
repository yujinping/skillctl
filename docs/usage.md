# 使用说明

`skills` 只有三条功能命令：

| 命令 | 只做什么 | 不做什么 |
| --- | --- | --- |
| `add` | 登记技能到 `skills.lock.json`；`--vendor` 才写仓库副本 | 不碰安装目录 |
| `update` | 刷新 lock（registry pin、builtin hash、vendor 副本） | 不碰安装目录 |
| `sync` | 按 lock 部署到安装目录，强制覆盖 | 不更新 lock、不提交 |

git 的 commit / push / rebase 由作者自己完成。

## lock

`skills.lock.json` 是唯一清单，随仓库入库：

```json
{
  "version": 2,
  "skills": [
    {
      "name": "handoff",
      "source": "registry",
      "repo": "https://github.com/yujinping/handoff.git",
      "ref": "main",
      "commit": "5c0fa1cc5207b0aa249a320bb227a764b500688c",
      "path": "skills/handoff",
      "tree_hash": "e15e...30c4"
    },
    {
      "name": "my-skill",
      "source": "builtin",
      "path": "skills/my-skill",
      "tree_hash": "9a2b...77c1"
    }
  ]
}
```

- `source`：`registry` / `builtin` / 省略或 `vendor`。
- `registry`、`vendor`：必须有 `repo`、`ref`、40 位 `commit`。
- `builtin`：不能有 `repo/ref/commit`；内容就是聚合仓库的 `skills/<name>`。
- `tree_hash`：内容摘要（相对路径 + 可执行位 + 文件 SHA-256，排序遍历），
  用于 `sync` 校验 lock 与内容一致。
- `builtin` 不 pin commit：版本跟聚合仓库的 ref 走。要冻结整体版本，给仓库打 tag。

## add

```bash
# 从集合站索引解析（默认 registry，不存仓库副本）
skills add handoff

# 临时指定索引地址
skills add handoff --registry https://example.com/skills.json

# 手工指定上游；默认 registry，--vendor 才在仓库保存副本
skills add handoff --repo https://github.com/yujinping/handoff.git --ref main
skills add handoff --repo ... --ref main --vendor

# 上游目录不在 skills/<name>
skills add handoff --repo ... --path path/to/skill

# 只登记已有目录（隐含 --vendor）
skills add handoff --repo ... --existing

# 重新登记 / 改 ref
skills add handoff --repo ... --ref v0.2.5 --force
```

- 省略 `--repo` 时读仓库配置 `[registry].index`，默认 `ref=main`、`path=skills/<name>`。
- 会校验上游 `SKILL.md` 的 frontmatter（`name` 一致、`description` 非空且 ≤1024 字符）。
- `add` **不安装**；装由 `skills sync` 负责。
- 自建技能不用 `add`：直接建 `skills/<name>/SKILL.md`，`skills update` 会自动登记成 `builtin`。
- vendor 转 registry 用 `skills update --migrate`，不要用 `add --force` 切来源。

## update

```bash
skills update                  # 刷新 lock 与 vendor 副本
skills update --dry-run        # 只看计划
skills update --check          # 有变化退出 1，不写文件（CI 用）
skills update --merge          # vendor 本地有改动时三方合并
skills update --to v0.2.5      # 本次更新到指定 ref / tag / commit
skills update --migrate        # vendor -> registry，删除仓库副本（需确认）
skills update --migrate --yes  # 非交互环境
```

顺序：

1. **重建 builtin**：扫描 `skills/`，只登记含有效 `SKILL.md` 的目录
   - 新目录 → 加 `source: "builtin"` + `tree_hash`；
   - 已有 builtin 且内容变化 → 刷新 `tree_hash`；
   - 空目录、缺 `SKILL.md`、frontmatter 不合法 → 不登记；原本登记过的条目一并移除；
   - 目录被删除 → 移除条目；
   - 已有 vendor 条目的目录不动。
2. **migrate**（可选）：vendor 条目改为 registry，删除仓库副本；安装目录由 `sync` 重建。
3. **刷新 registry / vendor**：
   - registry：解析上游新 commit，只更新 lock，不安装；
   - vendor：更新仓库副本；本地有改动默认拒绝，`--merge` 三方合并。

`update` 不保存安装目录的任何东西。`--check` / `--dry-run` 都不写文件；
`--check` 有变化退出 1，`--dry-run` 退出 0。registry / vendor 的刷新用工作池并发，
`--jobs N` 指定并发数（默认按 CPU 数自动，范围 1~9）。

## sync

```bash
# 作者机：读本地仓库 lock，部署到安装目录
skills sync
skills sync --dir /tmp/skills --dry-run

# 消费机：读远端仓库 lock，部署到安装目录
skills sync --from https://github.com/you/agents-skills.git --ref main
skills sync                    # 用 ~/.config/skills/config.toml 的 [remote]
```

- **作者模式**：当前目录（或 `--root`）能找到技能仓库时，用本地 lock；
  `builtin/vendor` 从仓库 `skills/<name>` 复制，`registry` 从官方仓库按 pin 拉取。
- **消费模式**：`--from` 或用户配置 `[remote].repo` 时，从远端 `ref` 的一个 commit
  读 lock + `builtin/vendor` 快照；`registry` 从官方仓库拉取。
- **强制部署**：目标已存在就替换；目标或安装根是软链时，先删除软链，再写真实目录。
- **默认清理**：只删“上次 `sync` 装过、本次 lock 已没有”的技能；托管集合记在
  安装目录的 `.skills-manifest.json`，没有该文件时只安装不删除；`--no-prune` 关闭清理。
- 不合并、不备份。
- `builtin` 会校验 `tree_hash` 与 lock 一致；不一致会报错并提示先 `update`。
- 只读消费：直接改安装目录的内容，下次 `sync` 会被覆盖。

`sync` 不更新 lock，也不提交。作者流程是：

```bash
skills update
git add -A && git commit -m "..." && git push
skills sync
```

## 配置

作者仓库：`<repo>/config/skills/config.toml`（旧的 `config/skillctl/config.toml` 仍可读，建议移过来）。
消费端：`~/.config/skills/config.toml`（`--config` > `SKILLS_CONFIG` > 默认）。

```toml
[install]
dir = "~/.agents/skills"

[registry]
index = "https://example.com/skills.json"

[remote]
repo = "https://github.com/you/agents-skills.git"
ref  = "main"
```

优先级：命令行参数 > 配置文件 > 内置默认值。

| 配置 | 覆盖参数 |
| --- | --- |
| `install.dir` | `--dir` |
| `remote.repo` | `--from` |
| `remote.ref` | `--ref` |
| `registry.index` | `add --registry` |

`--dry-run` / `--merge` / `--check` 这类行为开关不进配置。

## 镜像缓存

每个上游仓库在缓存目录下保留 bare mirror：

- 默认 `os.UserCacheDir()/skills/mirrors/<repo 哈希前 8 字节>.git`；
- `SKILLS_CACHE=/path` 可覆盖（缓存写到 `/path/mirrors`）；
- 只用于 `git archive` / `git show`，不产生工作区；
- 删掉没关系，下次重建。

## 限制

- 清理依赖 `.skills-manifest.json`：删掉该文件后，旧技能不会被自动清理。
- 清理发生在安装之后；`--dry-run` 只列出“将清理”不落盘。
- `sync` 覆盖安装目录，不保护本地改动；需要定制请改仓库。
- `builtin` 不 pin commit；要可复现就给聚合仓库打 tag，消费端 `--ref`。
- 绕过 `skills update` 直接 commit 会让 `tree_hash` 与内容不一致，`sync` 会报错。
- 私有 HTTPS 仓库需要先配 git credential helper；skills 不会交互式要密码。
- 没有独立的 status / verify / commit 命令；看部署计划用 `sync --dry-run`，
  看 lock 是否需要刷新用 `update --check`。
