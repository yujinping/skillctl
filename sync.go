package main

import (
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

type syncResult struct {
	Name   string `json:"name"`
	Action string `json:"action"` // fetched|unchanged|dirty|failed|linked|relinked|unlinked|skipped|conflict
	Detail string `json:"detail,omitempty"`
}

type dwsRun struct {
	Bin     string   `json:"bin"`
	Version string   `json:"version,omitempty"`
	Args    []string `json:"args"`
	Done    bool     `json:"done"`
}

// cmdSync 把仓库里的技能一次性落成可用安装：补齐文件、建安装软链、调 dws 装官方技能。
func cmdSync(args []string) int {
	fs := flag.NewFlagSet("sync", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	root, jsonOut := commonFlags(fs)
	cfgPath := fs.String("config", "", "配置文件（默认 <root>/"+configRelPath+"）")
	dry := fs.Bool("dry-run", false, "只显示计划，不改文件")
	force := fs.Bool("force", false, "把整目录软链迁移为真实目录，以便交给 dws 管理")
	noDWS := fs.Bool("no-dws", false, "跳过 dws 官方技能安装")
	noLink := fs.Bool("no-link", false, "只补齐技能文件，不建安装软链")
	commitFlag := fs.Bool("commit", false, "把 skills/ 下的本地变更提交（需确认）")
	pushFlag := fs.Bool("push", false, "提交后推送到上游（需同时 --commit）")
	noUpdate := fs.Bool("no-update", false, "不检查上游更新")
	mergeUpd := fs.Bool("merge", false, "上游更新遇到本地改动时做三方合并")
	yesFlag := fs.Bool("yes", false, "跳过提交确认")
	if !parseOrFail(fs, args) {
		return 2
	}
	if *pushFlag && !*commitFlag {
		return fail(fmt.Errorf("--push 需要同时加 --commit"))
	}
	if *commitFlag && *dry {
		return fail(fmt.Errorf("--commit 不能与 --dry-run 同用"))
	}
	a, err := newApp(*root)
	if err != nil {
		return fail(err)
	}
	defer a.close()

	cfg, cfgUsed, err := loadConfig(a.root, *cfgPath)
	if err != nil {
		return fail(err)
	}
	installDir := cfg.installDir()

	var results []syncResult
	failed := false
	fetched := 0
	linked, relinked, unchanged, conflicts := 0, 0, 0, 0

	// 0. 先校验 dws，避免迁移完安装目录才发现版本不够。
	var dr *dwsRun
	if *noDWS {
		// 显式关掉 dws 时，仓库里的副本全部按 git 技能链接，不留给 dws 的空位。
		cfg.DWS.Enabled = false
	}
	if cfg.DWS.Enabled && !*noLink {
		dr, err = preflightDWS(cfg)
		if err != nil {
			return fail(err)
		}
	}

	// 0.5 已被本地删除（git 里是 D）的技能视为主动下线：移出 lock，不按 lock 复活。
	deleted := map[string]bool{}
	if p, perr := collectGitPlan(a.root); perr == nil {
		for _, it := range p.Deleted {
			deleted[it.Name] = true
		}
	}
	unpinned := false

	// 0.6 默认把 lock 里的技能更新到上游最新（--no-update 跳过）；
	// 未纳入 git 的本地文件会保留，本地有改动的技能则跳过等 --merge。
	updated, skippedUpd := 0, 0
	if !*noUpdate {
		changedLock := false
		for i := range a.lock.Skills {
			ok, ch := a.updateOne(i, *mergeUpd, *dry, "", *jsonOut)
			if ch {
				updated++
				changedLock = true
			} else if !ok {
				skippedUpd++
			}
		}
		if changedLock && !*dry {
			if err := a.saveLock(); err != nil {
				return fail(err)
			}
		}
	}

	// 1. 按 lock 补齐缺失的技能文件；不改已有工作区。
	for i := range a.lock.Skills {
		e := a.lock.Skills[i]
		dest := a.dest(e.Name)
		if isDir(dest) {
			if a.pinnedDirty(e) {
				results = append(results, syncResult{e.Name, "dirty", "本地有改动，保留"})
			} else {
				results = append(results, syncResult{Name: e.Name, Action: "unchanged"})
			}
			continue
		}
		if deleted[e.Name] {
			if !*dry {
				a.unpin(e.Name)
				unpinned = true
			}
			results = append(results, syncResult{e.Name, "unpinned", "本地已删除，从 lock 移除"})
			continue
		}
		if *dry {
			results = append(results, syncResult{e.Name, "fetched", "将按 " + label(e.Commit, e.Tag) + " 拉取"})
			fetched++
			continue
		}
		if err := a.materialize(e); err != nil {
			fmt.Fprintf(os.Stderr, "%s: %v\n", e.Name, err)
			results = append(results, syncResult{e.Name, "failed", err.Error()})
			failed = true
			continue
		}
		results = append(results, syncResult{e.Name, "fetched", label(e.Commit, e.Tag)})
		fetched++
	}

	if unpinned && !*dry {
		if err := a.saveLock(); err != nil {
			return fail(err)
		}
	}

	// 2-5. 安装目录、dws、软链；--no-link 时只补齐文件，完全不碰安装目录。
	if !*noLink {
		linkable, migrating, code := prepareInstallDir(installDir, a.root, cfg, *dry, *force, *jsonOut)
		if code != 0 {
			return code
		}

		// dws 管理的技能若还是指向仓库的软链，先摘掉，避免 dws 写穿到 git 工作区。
		if dr != nil && !*dry {
			for _, n := range cfg.DWS.Skills {
				link := filepath.Join(installDir, n)
				fi, lerr := os.Lstat(link)
				if lerr != nil || fi.Mode()&os.ModeSymlink == 0 {
					continue
				}
				if err := os.Remove(link); err != nil {
					return fail(err)
				}
				results = append(results, syncResult{n, "unlinked", "交给 dws 管理"})
			}
		}

		// dws 先装官方技能：版本或技能名不对时尽早失败，不白建几十条链接。
		if dr != nil {
			if *dry {
				if !*jsonOut {
					fmt.Printf("dws: 将执行 %s %s\n", dr.Bin, strings.Join(dr.Args, " "))
				}
			} else if err := runSetup(dr, *jsonOut); err != nil {
				return fail(err)
			}
		}

		// 逐技能软链，跳过交给 dws 的技能。
		if linkable {
			names, err := a.linkNames(cfg)
			if err != nil {
				return fail(err)
			}
			for _, n := range names {
				dest := a.dest(n)
				if !isDir(dest) {
					continue
				}
				link := filepath.Join(installDir, n)
				// 迁移场景的 dry-run 里，安装目录还是整目录软链，
				// 逐一探测会误判为目标仓库里的真实目录，这里按“迁移后为空目录”处理。
				action, detail, err := ensureLink(link, dest, *dry, *dry && migrating)
				if err != nil {
					results = append(results, syncResult{n, "conflict", err.Error()})
					conflicts++
					failed = true
					continue
				}
				switch action {
				case "linked":
					linked++
				case "relinked":
					relinked++
				case "unchanged":
					unchanged++
					continue
				}
				results = append(results, syncResult{n, action, detail})
			}
		}
	}

	var commitSHA string
	var pushed bool
	if *commitFlag && *jsonOut {
		var cerr error
		_, commitSHA, pushed, cerr = commitSkills(a, *pushFlag, *yesFlag, true)
		if cerr != nil {
			return fail(cerr)
		}
	}

	if *jsonOut {
		printJSON(struct {
			Root       string       `json:"root"`
			Config     string       `json:"config"`
			InstallDir string       `json:"install_dir"`
			Updated    int          `json:"updated,omitempty"`
			Fetched    int          `json:"fetched"`
			Linked     int          `json:"linked"`
			Relinked   int          `json:"relinked"`
			Unchanged  int          `json:"unchanged"`
			Conflicts  int          `json:"conflicts"`
			Skills     []syncResult `json:"skills"`
			DWS        *dwsRun      `json:"dws,omitempty"`
			Commit     string       `json:"commit,omitempty"`
			Pushed     bool         `json:"pushed,omitempty"`
		}{a.root, cfgUsed, installDir, updated, fetched, linked, relinked, unchanged, conflicts, results, dr, commitSHA, pushed})
	} else {
		for _, r := range results {
			switch r.Action {
			case "unchanged":
				continue
			case "dirty":
				fmt.Printf("%s: 本地有改动，保留\n", r.Name)
			case "conflict":
				fmt.Printf("%s: 安装位置冲突：%s\n", r.Name, r.Detail)
			default:
				fmt.Printf("%s: %s %s\n", r.Name, r.Action, r.Detail)
			}
		}
		if !*noUpdate {
			fmt.Printf("上游更新: %d 个技能", updated)
			if skippedUpd > 0 {
				fmt.Printf("（%d 个本地有改动，跳过，可加 --merge）", skippedUpd)
			}
			fmt.Println()
		}
		fmt.Printf("\n文件: %d 个按 lock 拉取；安装链接: %d 新建, %d 修复, %d 已存在, %d 冲突\n",
			fetched, linked, relinked, unchanged, conflicts)
		if dr != nil {
			if dr.Done {
				fmt.Printf("dws: %s 已执行 skill setup\n", dr.Version)
			}
		}
		if *commitFlag {
			p, sha, did, cerr := commitSkills(a, *pushFlag, *yesFlag, false)
			if cerr != nil {
				return fail(cerr)
			}
			switch {
			case sha == "":
				fmt.Println("未提交")
			case did:
				fmt.Printf("已提交并推送 %s\n", sha)
			default:
				fmt.Printf("已提交 %s（未推送，加 --push 推送）\n", sha)
			}
			if !*pushFlag && p.Ahead > 0 {
				fmt.Printf("提示: 还有 %d 个提交未推送\n", p.Ahead)
			}
		} else if !*dry && !*jsonOut && interactive() {
			if err := interactiveGit(a); err != nil {
				fmt.Fprintf(os.Stderr, "错误: %v\n", err)
			}
		} else if !*dry {
			if p, perr := collectGitPlan(a.root); perr == nil {
				ad, del, md := p.counts()
				switch {
				case !p.empty() && p.Ahead > 0:
					fmt.Printf("提示: skills/ 有本地变更（+%d -%d ~%d），另有 %d 个提交未推送；运行 skillctl commit --push\n", ad, del, md, p.Ahead)
				case !p.empty():
					fmt.Printf("提示: skills/ 有本地变更（+%d -%d ~%d），运行 skillctl commit --push 提交并推送\n", ad, del, md)
				case p.Ahead > 0:
					fmt.Printf("提示: 当前分支有 %d 个提交未推送；运行 skillctl commit --push 或 git push\n", p.Ahead)
				}
			}
		}
	}

	if failed {
		return 1
	}
	return 0
}

// preflightDWS 解析 dws 路径、检查最低版本并拼好参数；不写任何文件。
func preflightDWS(cfg config) (*dwsRun, error) {
	bin := expandHome(cfg.DWS.Bin)
	if strings.ContainsRune(bin, os.PathSeparator) {
		if !isFile(bin) {
			return nil, fmt.Errorf("dws 不存在: %s", bin)
		}
	} else if p, lerr := exec.LookPath(bin); lerr == nil {
		bin = p
	} else {
		return nil, fmt.Errorf("PATH 中找不到 dws: %s", cfg.DWS.Bin)
	}

	ver, err := dwsVersion(bin)
	if err != nil {
		return nil, err
	}
	if cfg.DWS.MinVersion != "" && versionLess(ver, cfg.DWS.MinVersion) {
		return nil, fmt.Errorf("dws %s 低于配置要求的 %s，请先运行 dws upgrade（或临时加 --no-dws）", ver, cfg.DWS.MinVersion)
	}

	argv := []string{"skill", "setup", "--mode", cfg.DWS.Mode, "--target", cfg.DWS.Target, "--yes"}
	for _, s := range cfg.DWS.Skills {
		argv = append(argv, "-s", s)
	}
	return &dwsRun{Bin: bin, Version: ver, Args: argv}, nil
}

func runSetup(dr *dwsRun, quiet bool) error {
	cmd := exec.Command(dr.Bin, dr.Args...)
	if quiet {
		// JSON 模式保持 stdout 干净，dws 自身输出转到 stderr。
		cmd.Stdout = os.Stderr
	} else {
		cmd.Stdout = os.Stdout
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("dws skill setup 失败（可能需要 dws upgrade）: %w", err)
	}
	dr.Done = true
	return nil
}

var versionRe = regexp.MustCompile(`(\d+)\.(\d+)\.(\d+)`)

// dwsVersion 取 `dws version` 输出的第一个 x.y.z。
func dwsVersion(bin string) (string, error) {
	out, err := exec.Command(bin, "version").Output()
	if err != nil {
		return "", fmt.Errorf("读取 dws 版本失败: %w", err)
	}
	m := versionRe.FindStringSubmatch(string(out))
	if m == nil {
		return "", fmt.Errorf("无法解析 dws 版本: %s", strings.TrimSpace(string(out)))
	}
	return m[0], nil
}

// versionLess 比较 a < b，三段数字。
func versionLess(a, b string) bool {
	as, bs := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < 3; i++ {
		var ai, bi int
		if i < len(as) {
			ai, _ = strconv.Atoi(as[i])
		}
		if i < len(bs) {
			bi, _ = strconv.Atoi(bs[i])
		}
		if ai != bi {
			return ai < bi
		}
	}
	return false
}

// prepareInstallDir 确保安装根目录可用，返回是否可以逐技能建链、是否刚发生整目录迁移。
func prepareInstallDir(dir, root string, cfg config, dry, force, quiet bool) (linkable, migrating bool, code int) {
	info := func(format string, args ...any) {
		if !quiet {
			fmt.Printf(format, args...)
		}
	}
	fi, err := os.Lstat(dir)
	switch {
	case err == nil && fi.Mode()&os.ModeSymlink != 0:
		target, _ := filepath.EvalSymlinks(dir)
		repoSkills, _ := filepath.EvalSymlinks(filepath.Join(root, "skills"))
		if target != repoSkills {
			return false, false, fail(fmt.Errorf("%s 是软链，指向 %s，不是本仓库 skills/", dir, target))
		}
		if !cfg.DWS.Enabled {
			info("%s: 整目录软链，无需逐技能安装\n", dir)
			return false, false, 0
		}
		if !force {
			return false, false, fail(fmt.Errorf("%s 是整目录软链，dws 会写进 git 工作区；加 --force 迁移为真实目录", dir))
		}
		if dry {
			info("%s: 将迁移为真实目录\n", dir)
			return true, true, 0
		}
		if err := os.Remove(dir); err != nil {
			return false, false, fail(err)
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return false, false, fail(err)
		}
		info("%s: 已从整目录软链迁移为真实目录\n", dir)
		return true, true, 0
	case err != nil && os.IsNotExist(err):
		if dry {
			info("%s: 将创建\n", dir)
			return true, false, 0
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return false, false, fail(err)
		}
		return true, false, 0
	case err != nil:
		return false, false, fail(fmt.Errorf("检查 %s 失败: %w", dir, err))
	case !fi.IsDir():
		return false, false, fail(fmt.Errorf("%s 已存在且不是目录", dir))
	}
	return true, false, 0
}

// linkNames 返回需要建链的技能名：link_all 时是仓库全部技能，否则只有 lock 条目。
func (a *app) linkNames(cfg config) ([]string, error) {
	seen := map[string]bool{}
	var names []string
	add := func(n string) {
		if seen[n] || cfg.dwsManaged(n) {
			return
		}
		seen[n] = true
		names = append(names, n)
	}
	if cfg.Install.LinkAll {
		entries, err := os.ReadDir(filepath.Join(a.root, "skills"))
		if err != nil {
			return nil, fmt.Errorf("读取 skills/ 失败: %w", err)
		}
		for _, de := range entries {
			if !de.IsDir() || strings.HasPrefix(de.Name(), ".") {
				continue
			}
			if isFile(filepath.Join(a.root, "skills", de.Name(), "SKILL.md")) {
				add(de.Name())
			}
		}
	} else {
		for _, e := range a.lock.Skills {
			add(e.Name)
		}
	}
	sort.Strings(names)
	return names, nil
}

// ensureLink 保证 link 是指向 target 的软链；不删除真实目录。
// assumeAbsent 用于 dry-run 迁移：假装安装目录已清空。
func ensureLink(link, target string, dry, assumeAbsent bool) (action, detail string, err error) {
	if assumeAbsent {
		return "linked", "", nil
	}
	if !filepath.IsAbs(target) {
		if abs, aerr := filepath.Abs(target); aerr == nil {
			target = abs
		}
	}
	want := target
	if resolved, rerr := filepath.EvalSymlinks(target); rerr == nil {
		want = resolved
	}
	fi, lerr := os.Lstat(link)
	if os.IsNotExist(lerr) {
		if dry {
			return "linked", "", nil
		}
		return "linked", "", os.Symlink(target, link)
	}
	if lerr != nil {
		return "", "", lerr
	}
	if fi.Mode()&os.ModeSymlink == 0 {
		return "", "", fmt.Errorf("%s 已存在且不是软链", link)
	}
	got, evalErr := filepath.EvalSymlinks(link)
	if evalErr == nil && filepath.Clean(got) == filepath.Clean(want) {
		return "unchanged", "", nil
	}
	if dry {
		return "relinked", "", nil
	}
	if err := os.Remove(link); err != nil {
		return "", "", err
	}
	return "relinked", "", os.Symlink(target, link)
}

// materialize 按 lock 记录的 commit 直接落盘，不查上游、不动 lock。
func (a *app) materialize(e Entry) error {
	if e.Commit == "" {
		return fmt.Errorf("lock 中没有 commit，无法拉取")
	}
	tmp, err := a.tempDir()
	if err != nil {
		return err
	}
	if err := a.git.archive(e.Repo, e.Commit, e.Path, tmp); err != nil {
		return err
	}
	return replaceDir(a.dest(e.Name), tmp)
}
