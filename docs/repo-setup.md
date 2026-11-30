# 把仓库配置成 skillctl 技能仓库

目标：一个**私有 git 仓库**装下所有技能；新机器 clone 后跑一次 `skillctl sync`，得到和现有机器
完全相同的技能集合与版本。

## 仓库结构

```
my-skills/
├── skills.lock.json              # 版本清单，skillctl 维护，随仓库入库
├── config/skillctl/config.toml   # 可选：安装目录、要链哪些技能
└── skills/
    ├── handoff/                  # 第三方技能：由 add 从上游 vendor
    │   └── SKILL.md
    └── my-skill/                 # 自建技能：直接放在这里
        └── SKILL.md
```

约定：

- 每个技能是 `skills/<name>/` 目录，里面至少有 `SKILL.md`；
- `SKILL.md` 的 frontmatter 要有 `name`（与目录名一致）和 `description`（非空，≤1024 字符）；
- 第三方技能的版本由 `skills.lock.json` 记录，**不要手改**，用 `add` / `update` 维护；
- 自建技能不需要 lock 条目，`link_all = true` 时会自动被链接。

## 从零创建

### 1. 建仓库骨架

```bash
mkdir my-skills && cd my-skills
git init -b main
mkdir -p skills
```

只要目录里有 `.git` 和 `skills/`，skillctl 就能认出这是仓库根，不需要先有 lock 文件。

### 2. 收录第三方技能（可选）

```bash
skillctl add handoff \
  --repo https://github.com/yujinping/handoff.git \
  --ref main
```

输出类似：

```
handoff: 已收录 6acab19 -> /path/to/my-skills/skills/handoff（12 文件）
```

`add` 会同时创建 `skills.lock.json`，记录 `repo` / `ref` / `commit` / 目录哈希。
上游可以是 GitHub、Gitee、自建 GitLab、内网裸仓库或 `file://`，一个仓库里可以混多个来源。

已有目录想直接登记（不重新拉取）：

```bash
skillctl add my-skill --repo <url> --ref main --existing
```

### 3. 加自建技能

```bash
mkdir -p skills/my-skill
cat > skills/my-skill/SKILL.md <<'EOF'
---
name: my-skill
description: 一句话说明这个技能什么时候用。
---

# my-skill

按需写正文。
EOF
```

### 4. 写安装配置（可选，但推荐）

`config/skillctl/config.toml` 会跟着仓库走，新机器不用再手工配：

```toml
[install]
dir = "~/.agents/skills"   # 安装根目录，支持 ~
link_all = true            # true: 链 skills/ 下所有技能；false: 只链 lock 条目
```

### 5. 自检、提交、推送

首次 `verify` 如果提示「`~/.agents/skills` 指向别处」，那是安装软链还没建，属于警告，不影响校验结果。

```bash
skillctl verify          # 校验 frontmatter、name 一致性、description 长度
skillctl status          # 看 pin 与上游是否一致
git add -A
git commit -m "chore: 初始化技能仓库"
git remote add origin git@github.com:you/my-skills.git
git push -u origin main
```

## 新机器接入

```bash
# 1. 装 skillctl（二选一）
curl -fsSL https://raw.githubusercontent.com/yujinping/skillctl/main/install.sh | sh
go install github.com/yujinping/skillctl@latest

# 2. clone + 同步
git clone git@github.com:you/my-skills.git ~/my-skills
cd ~/my-skills && skillctl sync
```

`sync` 会按 lock 补齐缺失目录、在 `~/.agents/skills` 建好软链。之后**在任意目录**执行
`skillctl sync` 都可以，它会从安装目录反推仓库根。

## 日常维护

| 场景 | 做法 |
| --- | --- |
| 新增自建技能 | 建 `skills/<name>/SKILL.md` → `skillctl commit --push` |
| 删除技能 | 删目录 → `skillctl commit --push`（同名 lock 条目会一起移除，`sync` 不会复活） |
| 升级第三方技能 | `skillctl status` 看落后情况 → `skillctl update`（本地有改动时用 `--merge`） |
| 手动 commit 过没推送 | `skillctl commit --push`（工作区无变更时只推送） |
| 推送被远端拒绝（别人先推了） | 直接重试 `skillctl commit --push`：自动 fetch + 变基后重推，冲突时才需手动处理 |
| 本机安装对齐 | `skillctl sync` |
| 换机/重装 | clone 后 `skillctl sync` |

`sync` 结束若发现 `skills/` 有未提交变更，会提示运行 `skillctl commit --push`。

## 检查清单

- [ ] 远端是私有仓库（技能内容可能含内部流程）；
- [ ] 每个 `skills/<name>/` 里有 `SKILL.md`，`name` 与目录名一致；
- [ ] `skills.lock.json` 已入库，且没有被手工编辑；
- [ ] `config/skillctl/config.toml` 已入库（如果用了非默认安装目录）；
- [ ] `skillctl verify` 退出码为 0；
- [ ] 新机器按「clone → sync」跑通过一次。

## 常见问题

**`add` 报「未找到仓库根」**：确认当前目录或上级有 `.git` + `skills/`，或先建 `skills/` 目录；
也可以显式 `--root .`。

**新机器 `sync` 后 `~/.agents/skills` 是空的**：看 `config.toml` 的 `dir` 是否指向别处；
不在仓库内执行时需要默认安装目录才能反推仓库根。

**`status` 显示 `modified`**：工作区与 lock 记录的哈希不一致。要么是本地改过（`commit` 或
`update --merge`），要么是 `add --existing` 接入的目录还没被上游版本覆盖。