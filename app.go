package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type app struct {
	root     string
	lock     *Lock
	lockPath string
	git      *gitRunner
	temps    []string
}

func newApp(rootFlag string) (*app, error) {
	start := rootFlag
	if start == "" {
		wd, err := os.Getwd()
		if err != nil {
			return nil, err
		}
		start = wd
	}
	root, err := findRoot(start)
	if err != nil {
		if rootFlag != "" {
			return nil, err
		}
		// 不在仓库里时，从默认安装目录反推仓库根：这样任意目录都能执行 sync。
		r, ok := installRoot()
		if !ok {
			return nil, err
		}
		root = r
	}
	lockPath := filepath.Join(root, lockFileName)
	lock, err := loadLock(lockPath)
	if err != nil {
		return nil, err
	}
	g, err := newGitRunner()
	if err != nil {
		return nil, err
	}
	return &app{root: root, lock: lock, lockPath: lockPath, git: g}, nil
}

// installRoot 从默认安装目录反推仓库根。~/.agents/skills 有两种形态：
// 整目录软链指向 <root>/skills，或真实目录里装着指向 <root>/skills/<技能> 的逐技能软链。
func installRoot() (string, bool) {
	dir := expandHome("~/.agents/skills")
	if info, err := os.Lstat(dir); err == nil && info.Mode()&os.ModeSymlink != 0 {
		if real, err := filepath.EvalSymlinks(dir); err == nil && filepath.Base(real) == "skills" {
			root := filepath.Dir(real)
			if isFile(filepath.Join(root, lockFileName)) {
				return root, true
			}
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", false
	}
	for _, e := range entries {
		if e.Type()&os.ModeSymlink == 0 {
			continue
		}
		real, err := filepath.EvalSymlinks(filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		if filepath.Base(filepath.Dir(real)) != "skills" {
			continue
		}
		root := filepath.Dir(filepath.Dir(real))
		if isFile(filepath.Join(root, lockFileName)) {
			return root, true
		}
	}
	return "", false
}

func (a *app) close() {
	for _, dir := range a.temps {
		_ = os.RemoveAll(dir)
	}
	a.temps = nil
}

func (a *app) dest(name string) string {
	return filepath.Join(a.root, "skills", name)
}

func (a *app) tempDir() (string, error) {
	dir, err := os.MkdirTemp("", "skillctl-")
	if err != nil {
		return "", err
	}
	a.temps = append(a.temps, dir)
	return dir, nil
}

// selectEntries 把命令行里的技能名映射到 lock 下标。
func (a *app) selectEntries(names []string) (idxs []int, unknown []string) {
	if len(names) == 0 {
		for i := range a.lock.Skills {
			idxs = append(idxs, i)
		}
		return idxs, nil
	}
	pos := map[string]int{}
	for i := range a.lock.Skills {
		pos[a.lock.Skills[i].Name] = i
	}
	for _, n := range names {
		if i, ok := pos[n]; ok {
			idxs = append(idxs, i)
		} else {
			unknown = append(unknown, n)
		}
	}
	return idxs, unknown
}

// isDirty 判断工作区是否偏离 lock 记录的上游树。
func (a *app) isDirty(e Entry) bool {
	ts, err := hashTree(a.dest(e.Name))
	if err != nil {
		return false
	}
	return ts.Hash != e.TreeHash
}

func (a *app) saveLock() error {
	return a.lock.save(a.lockPath)
}

func nowUTC() string {
	return time.Now().UTC().Format(time.RFC3339)
}

func fail(err error) int {
	fmt.Fprintf(os.Stderr, "错误: %v\n", err)
	return 2
}

func printJSON(v any) {
	enc := jsonEncoder()
	if err := enc.Encode(v); err != nil {
		fmt.Fprintf(os.Stderr, "输出 JSON 失败: %v\n", err)
	}
}

// parseOrFail 统一处理 FlagSet 解析失败；允许参数跟在位置参数后面。
func parseOrFail(fs *flag.FlagSet, args []string) bool {
	if err := fs.Parse(reorderArgs(fs, args)); err != nil {
		return false
	}
	return true
}

// reorderArgs 把 flag 及其取值挪到位置参数前面，因为标准库 Parse 遇到第一个
// 位置参数就停止解析。
func reorderArgs(fs *flag.FlagSet, args []string) []string {
	var flags, pos []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			pos = append(pos, args[i+1:]...)
			break
		}
		if !strings.HasPrefix(a, "-") || a == "-" {
			pos = append(pos, a)
			continue
		}
		flags = append(flags, a)
		if strings.Contains(a, "=") {
			continue
		}
		name := strings.TrimLeft(a, "-")
		if !isBoolFlag(fs, name) && i+1 < len(args) {
			i++
			flags = append(flags, args[i])
		}
	}
	return append(flags, pos...)
}

func isBoolFlag(fs *flag.FlagSet, name string) bool {
	f := fs.Lookup(name)
	if f == nil {
		return false
	}
	bf, ok := f.Value.(interface{ IsBoolFlag() bool })
	return ok && bf.IsBoolFlag()
}
