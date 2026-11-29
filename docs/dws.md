# 可选集成：dws

> 这不是 skillctl 的核心能力。技能默认全部由仓库副本提供，`sync` 只做「按 lock 补齐 + 建软链」。
> 只有当某些技能由外部安装器（这里是钉钉的 `dws` 技能市场）维护时，才需要这一段。

## 适用场景

- 同一批技能既想入库、又想让厂商的安装器持续更新；
- 不想把厂商技能的大体积副本放进自己的 git 仓库；
- 能接受这些技能的内容由 `dws` 决定，`dws upgrade` 时会按官方清单覆盖。

反过来，如果这些技能需要本地精简、改动或长期冻结，就别交给 `dws`——留在仓库里更可控。

## 配置

在 `<仓库>/config/skillctl/config.toml` 里加 `[dws]` 段：

```toml
[dws]
enabled = true             # 打开后，下列技能由 dws 安装，仓库里不应再存副本
bin = "~/apps/bin/dws"     # dws 路径，支持 ~；默认从 PATH 找 dws
min_version = "1.0.62"     # 低于此版本 sync 直接报错，提示先 dws upgrade
mode = "multi"             # dws skill setup --mode
target = "agents"          # dws skill setup --target
skills = ["dingtalk-chat", "dingtalk-doc"]  # 必须显式列出
```

`skills` 必须显式写：`sync` 只把列为 `dws` 管理的技能从安装目录摘掉，其余照常按仓库副本建链，
避免误覆盖自建技能。

## 首次切换

```bash
skillctl sync --dry-run   # 看计划
skillctl sync --force     # 整目录软链 -> 真实目录，随后调 dws skill setup
skillctl sync             # 再次执行应全部「已存在」
```

`--force` 只影响安装目录形态：`~/.agents/skills` 原本是整目录软链时，必须先迁成真实目录，
否则 `dws` 会直接写穿 git 工作区。

## 日常

- `skillctl sync`：缺的补、链的修，并按配置调一次 `dws skill setup`；
- `skillctl sync --no-dws`：本次完全跳过 `[dws]`，全部按仓库副本链接（应急用）；
- `dws upgrade` 后跑一次 `skillctl sync`，确认安装目录状态。

## 注意

- `min_version` 依据的是 `dws` 自带的技能清单；版本太低时会直接失败，不会半途建一堆链接。
- `dws skill setup` 是增量安装，但 `dws upgrade` 会按新版本官方清单覆盖已装的预制技能；
  本地如果改过这些技能，改动会丢——这类技能不要交给 `dws`。