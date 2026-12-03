// skills 管理技能清单：lock 入库、update 刷新、sync 部署到安装目录。
package main

import (
	"flag"
	"fmt"
	"os"
	"runtime"
)

// version 是默认版本号，须与最新 git tag 一致：go install 不经 ldflags，用的就是它；
// make / CI 构建时再用 -ldflags -X main.version=... 覆盖。
var version = "0.2.0"

const usageText = `skills — 技能同步（lock 入库、update 刷新、sync 部署）

用法:
  skills add    <技能> [--repo URL] [--registry URL] [--ref REF] [--path DIR] [--commit SHA] [--vendor] [--existing] [--force]
  skills update [--dry-run] [--merge] [--to REF] [--migrate] [--yes] [--check] [--jobs N] [技能...]
  skills sync   [--dry-run] [--from URL] [--ref REF] [--dir DIR] [--config FILE] [--jobs N] [--no-prune]
  skills version | help

通用参数:
  --root DIR  仓库根（默认从当前目录向上查找 skills.lock.json 或 .git + skills/）

说明:
  skills.lock.json 是唯一清单：registry 从官方仓库拉，builtin 是仓库里的 skills/<name>，
  vendor 是仓库里的副本。update 只刷新 lock 与 vendor 副本，不碰安装目录；
  sync 只把 lock 强制部署到安装目录，遇到软链会删除软链并写入真实目录。
  sync 默认清理“上次装过、但已不在 lock 里”的技能（靠安装目录的 .skills-manifest.json
  记录，不碰手工放的目录）；没有本地记录时只安装不删除；--no-prune 可关闭清理。
  作者机：add/update 后用 git 自己提交推送；消费机：sync 加 --from 或配置 [remote] repo。
  update 每次都对账 skills/：新目录自动登记为 builtin，目录已删除的条目自动移除；
  没有有效 SKILL.md 的空目录/草稿目录不登记，原本登记过的条目也会随之移除；
  没有 skills/ 目录时跳过清理，避免只签出 lock 的仓库误删。
  update / sync 默认按 CPU 数自动并发（最多 9 路，--jobs 可显式指定 1~9），
  进度按实际开始顺序打到 stderr。
`

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	if len(args) == 0 {
		fmt.Print(usageText)
		return 2
	}
	cmd, rest := args[0], args[1:]
	switch cmd {
	case "add":
		return cmdAdd(rest)
	case "update":
		return cmdUpdate(rest)
	case "sync":
		return cmdSync(rest)
	case "version", "-v", "--version":
		fmt.Printf("skills %s\n", version)
		return 0
	case "help", "-h", "--help":
		fmt.Print(usageText)
		return 0
	default:
		fmt.Fprintf(os.Stderr, "未知命令 %q\n\n", cmd)
		fmt.Print(usageText)
		return 2
	}
}

// 并发数：不指定时按 CPU 数自动取，上限 9；显式 --jobs 时夹在 1~9。
const maxJobs = 9

func resolveJobs(flagVal, tasks int) int {
	if tasks < 1 {
		return 1
	}
	jobs := flagVal
	if jobs <= 0 {
		jobs = runtime.NumCPU()
	}
	if jobs < 1 {
		jobs = 1
	}
	if jobs > maxJobs {
		jobs = maxJobs
	}
	if jobs > tasks {
		jobs = tasks
	}
	return jobs
}

// commonFlags 注册所有子命令共用的参数。
func commonFlags(fs *flag.FlagSet) (root *string, jsonOut *bool) {
	root = fs.String("root", "", "仓库根目录（默认向上查找）")
	jsonOut = fs.Bool("json", false, "以 JSON 输出")
	return root, jsonOut
}
