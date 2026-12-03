# 从零搭一个技能仓库

目标：一个私有 git 仓库装 `skills.lock.json` + 自建技能；第三方技能由 registry 从官方仓库直拉。
作者改 lock 后用 git 提交推送；其他机器 `skills sync`。

## 仓库结构

```
my-skills/
├── skills.lock.json              # 唯一清单，随仓库入库
├── config/skills/config.toml     # 可选：安装目录、集合站索引
└── skills/
    ├── my-skill/                 # 自建技能（builtin）
    │   └── SKILL.md
    └── vendored/                 # 可选的 vendor 副本（--vendor）
        └── SKILL.md
```

- 每个技能目录至少要有 `SKILL.md`，frontmatter 有 `name`（与目录名一致）和 `description`。
- 第三方技能默认 **不在仓库里存副本**，lock 只记官方 repo/path/commit。
- 需要长期本地定制时才用 `skills add <name> --vendor`。

## 1. 建仓库

```bash
mkdir my-skills && cd my-skills
git init -b main
mkdir -p skills config/skills
```

## 2. 配置

```toml
# config/skills/config.toml
[install]
dir = "~/.agents/skills"

[registry]
index = "https://example.com/skills.json"
```

`[registry].index` 只用于 `add`；不配也可以直接 `add --repo`。

## 3. 收录第三方技能

```bash
# 集合站索引里有：直接登记，不存副本
skills add handoff

# 或手工指定上游（默认 registry）
skills add handoff --repo https://github.com/yujinping/handoff.git --ref main

# 需要仓库副本（长期本地定制）
skills add handoff --repo https://github.com/yujinping/handoff.git --vendor
```

`add` 只写 lock，不安装；安装由 `skills sync` 完成。

## 4. 加自建技能

```bash
mkdir -p skills/my-skill
cat >skills/my-skill/SKILL.md <<'EOF'
---
name: my-skill
description: 一句话说明这个技能什么时候用。
---

# my-skill

按需写正文。
EOF
```

不需要手工登记；`skills update` 会扫描 `skills/`，自动写入 `source: "builtin"` 和 `tree_hash`。

## 5. 刷新 lock、提交、部署

```bash
skills update                 # registry pin + builtin hash + vendor 副本
git diff                      # 审阅 skills.lock.json 与 skills/
git add -A
git commit -m "chore(skills): 更新技能"
git push

skills sync                   # 部署到 ~/.agents/skills
```

`update` 不碰安装目录；`sync` 不碰 lock。git 的提交推送完全由你控制。

## 新机器

### 作者机

```bash
git clone git@github.com:you/my-skills.git ~/my-skills
cd ~/my-skills
skills sync
```

之后改技能：`add` / 直接编辑 `skills/` → `skills update` → git 提交推送 → `skills sync`。

### 消费机（不 clone 仓库）

```toml
# ~/.config/skills/config.toml
[remote]
repo = "https://github.com/you/my-skills.git"
ref  = "main"

[install]
dir = "~/.agents/skills"
```

```bash
skills sync
```

消费端只装不提交；远端 push 之后，本机 `skills sync` 即可。

## 日常维护

| 场景 | 做法 |
| --- | --- |
| 新增自建技能 | 建 `skills/<name>/SKILL.md` → `skills update` → git 提交推送 |
| 删除自建技能 | 删目录 → `skills update`（会移除 lock 条目）→ git 提交推送 |
| 升级 registry 技能 | `skills update` → git 提交推送 → `skills sync` |
| 升级 vendor 技能 | `skills update`（本地有改动加 `--merge`）→ git 提交推送 → `skills sync` |
| 把 vendor 改为 registry | `skills update --migrate --yes` → git 提交推送 → `skills sync` |
| 本机部署 | `skills sync`（或 `--dry-run` 预览） |
| 检查 lock 是否最新 | `skills update --check` |

## 检查清单

- [ ] `skills.lock.json` 已入库，且由 `skills update` 维护；
- [ ] `skills/<name>/SKILL.md` 的 `name` 与目录名一致；
- [ ] 第三方技能没有不必要的仓库副本（需要定制才用 `--vendor`）；
- [ ] `config/skills/config.toml` 已入库（如果用了非默认安装目录或集合站索引）；
- [ ] 新机器按「clone → sync」或「配置 remote → sync」跑通过一次。

## 常见问题

**`add` 之后为什么没装？**
`add` 只登记 lock；运行 `skills sync` 才部署。

**`update` 之后安装目录没变？**
`update` 只刷新 lock 与仓库副本；部署用 `skills sync`。

**`sync` 报「内容与 lock 不一致」？**
自建技能绕过 `skills update` 改过，或 lock 未提交。先 `skills update`，再 `sync`。

**`sync` 会删掉我的本地文件吗？**
会覆盖 lock 中列出的技能目录；lock 之外的目录不动。安装目录如果是软链，会先删除软链再写真实目录。

**`add` 报「未配置技能集合站索引」？**
在 `config/skills/config.toml` 写 `[registry] index`，或 `add --repo` / `--registry URL`。
