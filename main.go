// skillctl 管理本仓库 vendor 的技能：lock 入库、dirty 检测、三方合并。
package main

import (
	"flag"
	"fmt"
	"os"
)

// version 是默认版本号，须与最新 git tag 一致：go install 不经 ldflags，用的就是它；
// make / CI 构建时再用 -ldflags -X main.version=... 覆盖。
var version = "0.1.9"

const usageText = `skillctl — 技能 vendor 管理（lock 入库、dirty 检测、三方合并）

用法:
  skillctl status  [--json] [--offline] [技能...]
  skillctl check   [--json] [--strict] [技能...]
  skillctl update  [--merge] [--dry-run] [--to REF] [技能...]
  skillctl add     <技能> --repo URL [--ref main] [--commit REF] [--path DIR] [--existing] [--force]
  skillctl sync    [--config FILE] [--dry-run] [--force] [--no-dws] [--no-link] [--commit] [--push] [--yes]
  skillctl commit  [--push] [--yes] [--json]
  skillctl verify  [--json]
  skillctl version

通用参数:
  --root DIR  仓库根（默认从当前目录向上查找 skills.lock.json 或 .git + skills/）

说明:
  lock 固定在 <root>/skills.lock.json，目标目录固定 <root>/skills/<技能>。
  status/check 只读；update 只改工作区，不 commit、不 push。
  update 默认拒绝覆盖本地改动，加 --merge 才做三方合并。
  sync 按 lock 补齐文件、建安装软链，并按 config/skillctl/config.toml 调 dws 装官方技能。
  commit 只把 skills/ 与 skills.lock.json 的变更提交（--push 才推送），提交前默认要求确认。
  推送被远端拒绝时会自动 fetch + 变基后重推；变基有冲突则中止并提示手动处理。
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
	case "status":
		return cmdStatus(rest)
	case "check":
		return cmdCheck(rest)
	case "update":
		return cmdUpdate(rest)
	case "add":
		return cmdAdd(rest)
	case "sync":
		return cmdSync(rest)
	case "commit":
		return cmdCommit(rest)
	case "verify":
		return cmdVerify(rest)
	case "version", "-v", "--version":
		fmt.Printf("skillctl %s\n", version)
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

// commonFlags 注册所有子命令共用的参数。
func commonFlags(fs *flag.FlagSet) (root *string, jsonOut *bool) {
	root = fs.String("root", "", "仓库根目录（默认向上查找）")
	jsonOut = fs.Bool("json", false, "以 JSON 输出")
	return root, jsonOut
}
