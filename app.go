package main

import (
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type app struct {
	root         string
	rootInferred bool
	lock         *Lock
	lockPath     string
	git          *gitRunner
	temps        []string
}

func newApp(rootFlag string) (*app, error) {
	start := rootFlag
	inferred := false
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
		inferred = true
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
	return &app{root: root, rootInferred: inferred, lock: lock, lockPath: lockPath, git: g}, nil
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
// treeFileSet 返回目录下所有文件的相对路径集合（slash 分隔）。
func treeFileSet(root string) (map[string]bool, error) {
	set := map[string]bool{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, relErr := filepath.Rel(root, p)
		if relErr != nil {
			return relErr
		}
		set[filepath.ToSlash(rel)] = true
		return nil
	})
	return set, err
}

// pinnedDirty 判断技能目录相对 lock 记录的 pinned 树是否有改动。
// 本地多出来的文件（未纳入 git）不算改动；只有 pin 版本里也存在的文件被改/删才算。
func (a *app) pinnedDirty(e Entry) bool {
	dest := a.dest(e.Name)
	if !isDir(dest) {
		return true
	}
	full, err := hashTree(dest)
	if err != nil {
		return true
	}
	if full.Hash == e.TreeHash {
		return false
	}
	tmp, err := a.tempDir()
	if err != nil {
		return true
	}
	if err := a.git.archive(e.Repo, e.Commit, e.Path, tmp); err != nil {
		return true
	}
	pinned, err := treeFileSet(tmp)
	if err != nil {
		return true
	}
	skip := map[string]bool{}
	_ = filepath.WalkDir(dest, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		rel, relErr := filepath.Rel(dest, p)
		if relErr != nil {
			return nil
		}
		relSlash := filepath.ToSlash(rel)
		if !pinned[relSlash] {
			skip[relSlash] = true
		}
		return nil
	})
	part, err := hashTreeSkip(dest, skip)
	if err != nil {
		return true
	}
	return part.Hash != e.TreeHash
}

func (a *app) isDirty(e Entry) bool {
	ts, err := hashTree(a.dest(e.Name))
	if err != nil {
		return false
	}
	return ts.Hash != e.TreeHash
}

// requireRepo 拒绝在“从安装目录反推出来的根”上做写操作，避免在任意目录误改真实仓库。
func (a *app) requireRepo() error {
	if a.rootInferred {
		return fmt.Errorf("当前目录不是技能仓库（没有 %s），请 cd 到仓库目录或加 --root 指定", lockFileName)
	}
	return nil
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
