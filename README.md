# skillctl

把技能目录当作**上游仓库的 vendor 副本**来管理：版本清单 `skills.lock.json` 随技能仓库入库，
每个技能记录来源仓库、上游目录和 commit。换台机器 clone 后，`skillctl status` 就能告诉你
哪些技能落后于上游、哪些被本地改过；`update` 在本地有改动时默认拒绝，显式 `--merge` 才做三方合并。

替代 `npx skills update` 那种整包重装：版本记录跟着代码走（不是 `~/.agents/`），
上游可以是任意 git remote（GitHub / Gitee / 自建 / `file://`），运行时只有一个 Go 二进制。

## 亮点

- **版本跟着代码走**：`skills.lock.json` 和技能目录一起入库，每个技能 pin 到具体 commit。
  换电脑、换 CI、回滚历史版本，拿到的是同一份技能，不依赖本地缓存或某个技能市场。
- **上游不挑**：GitHub、Gitee、自建 GitLab、内网裸仓库、`file://` 都行；一个仓库里可以混着
  多个来源，`add` 时各自登记。
- **本地改动不丢**：`update` 发现工作区被改过默认拒绝；确需合并时 `--merge` 做三方合并
  （base = pin、ours = 工作区、theirs = 上游新版本），冲突留在文件里由你决定。
- **改动能回流**：新增、删除、修改过的技能会被 `commit` 识别，确认后提交（`--push` 再推远端）；
  删除的技能同时从 lock 移除，不会被下次 `sync` 复活；有提交没推送时 `sync` 也会提醒。
  远端有别人新推的提交时会自动 fetch + 变基后重推（有冲突则中止并提示手动处理），不用先 `git pull`。
- **一条命令装好一台机器**：`skillctl sync` 先按 lock 把上游更新到 pin、补齐缺失技能，再在
  `~/.agents/skills` 建好软链；本地多出来的、还没纳入 git 的文件不会被删。新电脑/服务器上
  clone 完直接跑，之后在**任意目录**执行都能找到仓库。
- **安装描述可入库**：`config/skillctl/config.toml` 跟仓库一起走，安装目录、链哪些技能都能固定下来。
- **CI 友好**：`check` 有更新退出 1，`--strict` 连本地改动/缺失也算失败；`--json` 便于脚本消费。
- **离线自检**：`verify` 不联网，校验 frontmatter、name 一致性、description 长度和安装软链。
- **单二进制**：Go 静态编译，macOS / Linux / Windows 五个平台，无运行时依赖。

## 安装

从 [Releases](https://github.com/yujinping/skillctl/releases) 下载对应平台二进制，或：

```bash
curl -fsSL https://raw.githubusercontent.com/yujinping/skillctl/main/install.sh | sh
# 默认装到 ~/.local/bin，可用 BIN_DIR=/usr/local/bin 覆盖
```

有 Go 工具链时：

```bash
go install github.com/yujinping/skillctl@latest
# 装到 $(go env GOPATH)/bin，需确认它不会遮住 ~/.local/bin 里的版本
```

## 快速开始

```bash
cd your-skills-repo
skillctl add handoff --repo https://github.com/yujinping/handoff.git --ref main
skillctl status                 # 看 pin 与上游
skillctl update                 # 干净时整体替换；本地有改动会拒绝
skillctl update handoff --merge # 三方合并 base=pin / ours=工作区 / theirs=上游新版本
skillctl check                  # CI / pre-commit：有更新退出 1
skillctl verify                 # 不联网：frontmatter、目录、安装软链
skillctl sync                   # 更新上游 + 补齐技能 + 建安装软链
skillctl commit --push          # 提交新增/删除/修改的技能并推送（需确认）
```

约定：技能目录固定为 `skills/<name>`，lock 在仓库根；`update`/`sync` 只改工作区，只有 `commit` 会提交，且默认需要确认。

从零建一个技能仓库（含目录约定、`add` 收录、新机器接入、日常维护清单）见 [docs/repo-setup.md](docs/repo-setup.md)。

## 命令

| 命令 | 作用 |
| --- | --- |
| `status` | 对比 pin / 上游 / 工作区，输出 `ok`、`update (+N)`、`modified`、`missing`、`error` |
| `check` | 有更新退出 1；`--strict` 时本地改动/缺失也退出 1 |
| `update` | 干净直接替换；`--merge` 三方合并；`--dry-run` 只看计划；`--to REF` 一次性指定版本 |
| `add` | 登记上游；`--existing` 只登记已有目录；`--commit` 跟踪分支但 pin 到指定版本 |
| `verify` | 本地校验 frontmatter、name 一致性、description 长度、`~/.agents/skills` 软链 |
| `sync` | 默认先按 lock 更新上游，再补缺失、建/修安装软链；`--no-update` 跳过更新，`--force` 把整目录软链迁移成真实目录 |
| `commit` | 只提交 `skills/` 与 lock 的变更；`--push` 推送；默认逐条确认 |

所有命令支持 `--root DIR`；`status`、`check`、`sync` 支持 `--json`。退出码：`0` 正常，`1` 有更新或拒绝执行，`2` 参数/网络/仓库错误。

## 一键安装 / 同步

`skillctl sync` 读仓库里的 `config/skillctl/config.toml`，把 clone 下来的仓库变成这台机器可用的技能安装：
先按 lock 把每个技能更新到 pin（本地有改动会跳过，可用 `--merge` 三方合并），再补齐缺失目录、
给 `~/.agents/skills` 建软链。本地多出来、尚未纳入 git 的文件在更新时会被原样保留。
新机器只需：装 `skillctl` → clone 技能仓库 → `skillctl sync`；之后在任意目录执行都可以，`sync` 会从安装目录反推仓库根。
本机新增或删除了技能，用 `skillctl commit --push` 把变更送回技能仓库，其他机器下次 `sync` 就能拿到。

```toml
[install]
dir = "~/.agents/skills"   # 安装根目录，支持 ~
link_all = true            # true: 链 skills/ 下所有技能；false: 只链 lock 条目
```

字段与迁移细节见 [docs/usage.md](docs/usage.md#sync)。

## 可选集成

如果某些技能由外部安装器维护（例如钉钉的 `dws` 技能市场），可以在同一个 `config.toml` 里加
`[dws]` 段，让 `sync` 把它们交给该安装器，仓库里不再保存副本。这是可选能力，不配置时
`sync` 只做「更新 + 补齐 + 建软链」。见 [docs/dws.md](docs/dws.md)。

## 文档

- [docs/repo-setup.md](docs/repo-setup.md)：把一个仓库配置成 skillctl 技能仓库（从零到新机器接入）
- [docs/usage.md](docs/usage.md)：lock 格式、三方合并细节、镜像缓存、已知限制
- [docs/dws.md](docs/dws.md)：可选集成，把官方技能交给 dws 管理

## 开发

```bash
make build   # bin/skillctl
make e2e     # 本地 file:// 仓库跑完整场景
make check   # vet + e2e
make install # -> ~/.local/bin/skillctl
```

版本号取自 git tag，构建时注入；发版只需打 `v*` tag。

推 `v*` tag 会触发 GitHub Actions 构建五平台二进制并发布 Release。

## License

MIT