# 技能集合站

集合站只提供**索引 JSON**：技能名 → 官方 git 仓库。技能内容始终从官方仓库拉取，
skills 不托管、不缓存技能正文（只有 `git` 的 bare mirror 缓存）。

## 配置

```toml
[registry]
index = "https://example.com/skills.json"
```

- 支持 `http(s)://`、`file://`、本地路径；本地相对路径按仓库根解析。
- 只在 `skills add <name>` 不带 `--repo` 时读取。
- 临时覆盖：`skills add <name> --registry URL`。

## 索引格式

```json
{
  "version": 1,
  "skills": [
    {
      "name": "handoff",
      "repo": "https://github.com/yujinping/handoff.git",
      "ref": "main",
      "path": "skills/handoff"
    }
  ]
}
```

- `ref` 省略用 `main`；`path` 省略用 `skills/<name>`。
- `name` 必须是小写字母、数字、连字符；重名报错。
- `path` 不允许绝对路径或 `..` 越界。
- `description` 等额外字段可以保留，当前不参与安装。
- 索引不锁版本：`add` 会把 `ref` 当前 commit 写进 lock，之后以 lock 为准。

## 新增

```bash
skills add handoff
```

流程：

1. 读 `[registry].index`，解析 repo/ref/path；
2. `ls-remote` 取当前 commit；
3. 校验上游 `SKILL.md` frontmatter；
4. 写 lock（`source: "registry"`，记录 commit/tree_hash）；
5. 不复制、不安装。

安装由 `skills sync` 完成：

```bash
skills sync
```

## 更新

```bash
skills update          # 刷新 registry pin，只改 lock
skills update --to v0.2.5
skills update --check  # CI：有变化退出 1
```

`update` 不碰安装目录；部署仍用 `skills sync`。

## 与 builtin / vendor 的关系

- **builtin**：仓库自己的 `skills/<name>`，由 `skills update` 扫描登记；不需要集合站。
- **vendor**：仓库里保存的上游副本，由 `skills add --vendor` 创建；
  想改成 registry 用 `skills update --migrate`（删除仓库副本，保留上游 pin）。

全部迁到 registry 后，仓库里只剩 `skills.lock.json` + 自建 `skills/`；
消费端 `skills sync` 时：

- registry 条目 → 官方仓库；
- builtin 条目 → 聚合仓库同一快照的 `skills/<name>`。

## 私有索引

索引没有鉴权。私有索引请用带 token 的内部地址或 `file://`，不要把敏感 token 提交进仓库。
私有 git 仓库的认证由 git credential helper 负责；skills 不会交互式询问密码。
