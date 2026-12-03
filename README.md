# skills

把技能当**可锁定的清单**来管理：`skills.lock.json` 记录每个技能的来源与版本，
作者机器改 lock 后自己用 git 提交推送；其他机器 `sync` 从仓库/官方源强制部署到安装目录。
skills 不再承担 commit / push / rebase，git 的事归 git。

仓库名仍是 `yujinping/skillctl`，可执行文件叫 `skills`。

## 三种技能

| 来源 | lock `source` | 内容在哪 | 谁更新 |
| --- | --- | --- | --- |
| `registry` | `"registry"` | 官方 git 仓库 `repo@commit:path` | `skills update` 解析上游 |
| `builtin` | `"builtin"` | 本仓库 `skills/<name>` | `skills update` 刷新 hash |
| `vendor` | 省略 / `"vendor"` | 本仓库 `skills/<name>`（上游副本） | `skills update` 更新副本 |

`skills.lock.json` 是唯一清单；`skills sync` 只按它部署，不扫描、不猜测。

## 安装

```bash
curl -fsSL https://raw.githubusercontent.com/yujinping/skillctl/main/install.sh | sh
# -> ~/.local/bin/skills
```

或者从源码构建：

```bash
make build                       # -> bin/skills
go build -o ~/.local/bin/skills . # go install 的产物名仍是 skillctl，所以用 build
```

## 作者机

```bash
# 第三方：从集合站索引登记，不存仓库副本
# （需要 config/skills/config.toml 里有 [registry].index，或使用下面的 --repo）
skills add handoff

# 需要本地定制：在仓库保存副本
skills add handoff --repo https://github.com/yujinping/handoff.git --vendor

# 自建技能：直接建目录
mkdir -p skills/my-skill
cat >skills/my-skill/SKILL.md <<'EOF'
---
name: my-skill
description: 一句话说明。
---
EOF

# 刷新 lock：registry pin + builtin 条目 + vendor 副本
skills update

# git 自己提交推送
git add -A
git commit -m "chore(skills): 更新技能"
git push

# 部署到本机安装目录
skills sync
```

`update` 不碰安装目录；`sync` 不碰 lock。

## 消费机

`~/.config/skills/config.toml`：

```toml
[remote]
repo = "https://github.com/you/agents-skills.git"
ref  = "main"

[install]
dir = "~/.agents/skills"
```

之后：

```bash
skills sync
```

`sync` 会：

- 从远端 `ref` 读 `skills.lock.json`，按 lock 拉取；
- `builtin` / `vendor` 从同一个远端快照取，`registry` 从官方仓库取；
- **强制覆盖**安装目录：被管控的技能如果是软链，删除软链，写真实目录；
- **默认清理**：删除“上次由 `sync` 装过、但已不在 lock 里”的技能（靠安装目录的
  `.skills-manifest.json` 记录）；手工放进安装目录的目录不动，`--no-prune` 可关闭；
- 不合并、不备份。

## 命令

| 命令 | 作用 |
| --- | --- |
| `add` | 登记技能：集合站索引 / `--repo` / `--vendor` / `--existing` |
| `update` | 刷新 lock：扫描 builtin、registry pin、vendor 副本；`--migrate` 把 vendor 转 registry |
| `sync` | 按 lock 部署到安装目录并清理已移除的技能；`--from` 走远端，默认读配置 |

```bash
skills update --dry-run      # 看计划
skills update --check        # 有变化退出 1（不写文件）
skills update --migrate      # vendor -> registry，删除仓库副本（需 --yes）
skills sync --dry-run        # 看部署计划
skills sync --from URL       # 临时覆盖远端仓库
skills sync --dir DIR        # 临时覆盖安装目录
skills sync --no-prune       # 保留 lock 之外的已装技能
skills update --jobs 9       # 并发数（默认按 CPU 数自动，1~9）
```

所有命令支持 `--root DIR`；`update` / `sync` 支持 `--json`。

## lock 格式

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

- `commit` 是 registry/vendor 的权威 pin；`builtin` 不 pin commit，跟仓库 ref 走。
- `tree_hash` 是内容摘要，用来校验安装内容与 lock 一致。
- `builtin` 的版本就是聚合仓库的 `ref`；要冻结整体版本，给仓库打 tag，消费端 `--ref v1.2.0`。

## 配置

- 作者：`<repo>/config/skills/config.toml`
- 消费：`~/.config/skills/config.toml`（`--config` > `SKILLS_CONFIG` > 默认）
- 优先级：命令行参数 > 配置文件 > 内置默认值

```toml
[install]
dir = "~/.agents/skills"

[registry]
index = "https://example.com/skills.json"  # 仅 add 使用

[remote]
repo = "https://github.com/you/agents-skills.git"
ref  = "main"
```

## 注意

- `sync` 是强制部署：直接改 `~/.agents/skills` 的内容会在下次 `sync` 被覆盖；要改请改仓库里的 `skills/<name>`，跑 `update` 再 `sync`。
- `builtin` 的 `tree_hash` 由 `update` 维护；绕过 `skills update` 直接 git commit 可能导致 lock 与内容不一致，`sync` 会报错。
- `sync` 默认只清理“自己装过、且已不在 lock 里”的技能；首次运行或没有
  `.skills-manifest.json` 时只安装不删除，手工放的目录永远不动。
- 私有 HTTPS 仓库请先配置 git credential helper；skills 不会交互式询问密码。
- 镜像缓存在 `~/.cache/skills/mirrors`（`SKILLS_CACHE` 可覆盖），删除后会重建。

## 文档

- [docs/usage.md](docs/usage.md)：lock、update、sync、配置与限制
- [docs/repo-setup.md](docs/repo-setup.md)：从零搭一个技能仓库
- [docs/registry.md](docs/registry.md)：集合站索引格式

## 开发

```bash
make build   # bin/skills
make e2e     # 本地 file:// 仓库跑完整场景
make check   # vet + test + e2e
make install # -> ~/.local/bin/skills
```

版本号取自 git tag，构建时注入；发版打 `v*` tag。

## License

MIT
