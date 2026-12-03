package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

type syncItem struct {
	Name   string `json:"name"`
	Source string `json:"source"` // registry | builtin | vendor
	Action string `json:"action"` // installed | skipped | error
	Detail string `json:"detail,omitempty"`
}

// cmdSync 把 lock 部署到安装目录：强制覆盖，managed 技能若是软链则换成真实目录。
// 作者模式读本地仓库 lock；消费模式用 --from / 用户配置的 remote.repo 读远端 lock。
func cmdSync(args []string) int {
	fs := flag.NewFlagSet("sync", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	root, jsonOut := commonFlags(fs)
	from := fs.String("from", "", "远端技能仓库 URL（省略时用本地仓库或用户配置的 remote.repo）")
	ref := fs.String("ref", "", "远端 ref（默认配置值或 main）")
	dir := fs.String("dir", "", "安装目录（默认配置 [install].dir）")
	cfgPath := fs.String("config", "", "配置文件（默认仓库 config 或 ~/.config/skills/config.toml）")
	dry := fs.Bool("dry-run", false, "只显示计划，不改文件")
	prune := fs.Bool("prune", true, "清理安装目录中已不在 lock 里的技能（默认开启）")
	noPrune := fs.Bool("no-prune", false, "关闭清理，保留 lock 之外的已装技能")
	jobsFlag := fs.Int("jobs", 0, "并发数（默认自动，1~9）")
	if !parseOrFail(fs, args) {
		return 2
	}

	start := *root
	if start == "" {
		wd, err := os.Getwd()
		if err != nil {
			return fail(err)
		}
		start = wd
	}
	_, rootErr := findRoot(start)
	if *root != "" && rootErr != nil {
		return fail(rootErr)
	}
	remoteMode := *from != ""

	var a *app
	var cfg config
	var cfgUsed string
	var err error
	if !remoteMode && rootErr == nil {
		a, err = newApp(*root)
		if err != nil {
			return fail(err)
		}
		defer a.close()
		cfg, cfgUsed, err = loadConfig(a.root, *cfgPath)
		if err != nil {
			return fail(err)
		}
	} else {
		remoteMode = true
		cfg, cfgUsed, err = loadUserConfig(*cfgPath)
		if err != nil {
			return fail(err)
		}
	}

	repo := *from
	if remoteMode && repo == "" {
		repo = cfg.remoteRepo()
	}
	repo = expandHome(repo)
	refVal := *ref
	if remoteMode && refVal == "" {
		refVal = cfg.remoteRef()
	}
	if remoteMode && repo == "" {
		return fail(fmt.Errorf("未配置远端技能仓库：写 %s 的 [remote] repo，或加 --from URL", cfgUsed))
	}

	installDir := *dir
	if installDir == "" {
		installDir = cfg.installDir()
	}
	installDir = expandHome(installDir)

	var g *gitRunner
	if a != nil {
		g = a.git
	} else {
		g, err = newGitRunner()
		if err != nil {
			return fail(err)
		}
	}

	temps := []string{}
	var tempsMu sync.Mutex
	defer func() {
		for _, d := range temps {
			_ = os.RemoveAll(d)
		}
	}()
	newTemp := func() (string, error) {
		d, terr := os.MkdirTemp("", "skills-")
		if terr != nil {
			return "", terr
		}
		tempsMu.Lock()
		temps = append(temps, d)
		tempsMu.Unlock()
		return d, nil
	}

	var plan []Entry
	var remoteCommit string
	if remoteMode {
		sha, _, lerr := g.lsRemote(repo, refVal)
		if lerr != nil {
			return fail(lerr)
		}
		remoteCommit = sha
		b, serr := g.show(repo, sha, lockFileName)
		if serr != nil {
			return fail(serr)
		}
		lock, perr := parseLock(b, repo+"@"+refVal+":"+lockFileName)
		if perr != nil {
			return fail(perr)
		}
		plan = lock.Skills
	} else {
		plan = a.lock.Skills
	}

	// 先亮出来源和安装目录：拉取/解包可能耗时几十秒，否则看起来像卡死。
	if !*jsonOut {
		if remoteMode {
			fmt.Printf("同步来源: %s@%s (%s)\n", repo, refVal, shortSHA(remoteCommit))
		} else if a != nil {
			fmt.Printf("同步来源: 本地仓库 %s\n", a.root)
		}
		fmt.Printf("安装目录: %s\n", installDir)
	}

	if !*dry {
		converted, cerr := ensureRealInstallDir(installDir)
		if cerr != nil {
			return fail(cerr)
		}
		if converted && !*jsonOut {
			fmt.Printf("安装目录: %s 已替换为真实目录\n", installDir)
		}
	} else if fi, lerr := os.Lstat(installDir); lerr == nil && fi.Mode()&os.ModeSymlink != 0 && !*jsonOut {
		fmt.Printf("安装目录: %s 是软链，将删除软链并写真实目录\n", installDir)
	}

	jobs := resolveJobs(*jobsFlag, len(plan))
	runOne := func(e Entry) syncItem {
		item := syncItem{Name: e.Name, Source: sourceOf(e), Action: "installed"}
		target := filepath.Join(installDir, e.Name)
		if *dry {
			item.Action = "planned"
			item.Detail = "将覆盖 " + target
			if fi, lerr := os.Lstat(target); lerr == nil && fi.Mode()&os.ModeSymlink != 0 {
				item.Detail = "将删除软链并写入真实目录: " + target
			}
			return item
		}
		failOne := func(err error) syncItem {
			fmt.Fprintf(os.Stderr, "%s: %v\n", e.Name, err)
			item.Action = "error"
			item.Detail = err.Error()
			return item
		}
		var src string
		switch {
		case e.remote():
			tmp, terr := newTemp()
			if terr != nil {
				return failOne(terr)
			}
			if err := g.archive(e.Repo, e.Commit, e.Path, tmp); err != nil {
				return failOne(err)
			}
			if err := verifyTree(tmp, e); err != nil {
				return failOne(err)
			}
			src = tmp
		case remoteMode:
			tmp, terr := newTemp()
			if terr != nil {
				return failOne(terr)
			}
			if err := g.archive(repo, remoteCommit, e.Path, tmp); err != nil {
				return failOne(err)
			}
			if e.builtin() {
				if err := verifyTree(tmp, e); err != nil {
					return failOne(err)
				}
			}
			src = tmp
		default:
			src = a.dest(e.Name)
			if !isDir(src) {
				return failOne(fmt.Errorf("源目录不存在: %s（先运行 skills update 修复 builtin，或检查 vendor 目录）", src))
			}
			if e.builtin() {
				if err := verifyTree(src, e); err != nil {
					return failOne(fmt.Errorf("%v（先运行 skills update）", err))
				}
			}
		}
		if err := replaceDir(target, src); err != nil {
			return failOne(err)
		}
		return item
	}

	results := make([]syncItem, len(plan))
	if *dry {
		for i, e := range plan {
			results[i] = runOne(e)
		}
	} else {
		var wg sync.WaitGroup
		sem := make(chan struct{}, jobs)
		progress := 0
		for i, e := range plan {
			progress++
			wg.Add(1)
			sem <- struct{}{}
			if !*jsonOut {
				fmt.Fprintf(os.Stderr, "[%d/%d] %s（%s）\n", progress, len(plan), e.Name, sourceOf(e))
			}
			go func(i int, e Entry) {
				defer wg.Done()
				defer func() { <-sem }()
				results[i] = runOne(e)
			}(i, e)
		}
		wg.Wait()
	}
	failed := false
	for _, r := range results {
		if r.Action == "error" {
			failed = true
		}
	}

	// 清理：只删“上次 sync 装过、本次 lock 已不再包含”的目录；
	// 没有本地记录时只安装，不删除任何东西。
	pruned := []string{}
	pruneEnabled := *prune && !*noPrune
	lockNames := make(map[string]bool, len(plan))
	for _, e := range plan {
		lockNames[e.Name] = true
	}
	managed, hadManifest, merr := readManifest(installDir)
	if merr != nil {
		return fail(merr)
	}
	preserveManifest := pruneEnabled && hadManifest && len(plan) == 0 && len(managed) > 0
	if pruneEnabled && hadManifest {
		if preserveManifest {
			if !*jsonOut {
				fmt.Fprintln(os.Stderr, "提示: lock 中没有技能，跳过清理（避免误删安装目录）")
			}
		} else {
			for name := range managed {
				if lockNames[name] || !nameRe.MatchString(name) {
					continue
				}
				target := filepath.Join(installDir, name)
				if _, lerr := os.Lstat(target); lerr != nil {
					if os.IsNotExist(lerr) {
						continue
					}
					return fail(lerr)
				}
				if *dry {
					pruned = append(pruned, name)
					if !*jsonOut {
						fmt.Printf("%s: 将清理（不在 lock 中）\n", name)
					}
					continue
				}
				if rerr := os.RemoveAll(target); rerr != nil {
					fmt.Fprintf(os.Stderr, "%s: 清理失败: %v\n", name, rerr)
					failed = true
					continue
				}
				pruned = append(pruned, name)
				if !*jsonOut {
					fmt.Printf("%s: 已清理（不在 lock 中）\n", name)
				}
			}
			sort.Strings(pruned)
		}
	}
	if !*dry && !preserveManifest {
		names := make([]string, 0, len(plan))
		for _, e := range plan {
			names = append(names, e.Name)
		}
		if werr := writeManifest(installDir, names); werr != nil {
			return fail(werr)
		}
	}

	if *jsonOut {
		printJSON(struct {
			Mode       string     `json:"mode"` // local | remote
			Repo       string     `json:"repo,omitempty"`
			Ref        string     `json:"ref,omitempty"`
			Commit     string     `json:"commit,omitempty"`
			InstallDir string     `json:"install_dir"`
			DryRun     bool       `json:"dry_run,omitempty"`
			Pruned     []string   `json:"pruned,omitempty"`
			Skills     []syncItem `json:"skills"`
		}{syncMode(remoteMode), repo, refVal, remoteCommit, installDir, *dry, pruned, results})
	} else {
		installed := 0
		for _, r := range results {
			switch r.Action {
			case "planned":
				fmt.Printf("%s: 将安装（%s）%s\n", r.Name, r.Source, r.Detail)
			case "error":
				fmt.Printf("%s: 失败 %s\n", r.Name, r.Detail)
			default:
				installed++
			}
		}
		if !*dry {
			if installed > 0 {
				fmt.Printf("已安装 %d 个技能，安装目录 %s\n", installed, installDir)
			}
			if len(pruned) > 0 {
				fmt.Printf("已清理 %d 个不在 lock 中的技能: %s\n", len(pruned), strings.Join(pruned, ", "))
			}
			if failed {
				fmt.Printf("失败 %d 个，见上方错误；修好后重跑 skills sync\n", len(results)-installed)
			}
		} else if len(pruned) > 0 {
			fmt.Printf("将清理 %d 个不在 lock 中的技能: %s\n", len(pruned), strings.Join(pruned, ", "))
		}
	}
	if failed {
		return 1
	}
	return 0
}

func syncMode(remote bool) string {
	if remote {
		return "remote"
	}
	return "local"
}

func sourceOf(e Entry) string {
	switch {
	case e.remote():
		return "registry"
	case e.builtin():
		return "builtin"
	default:
		return "vendor"
	}
}

// ensureRealInstallDir 确保安装根是真实目录；如果是软链，删掉软链再建目录。
func ensureRealInstallDir(dir string) (bool, error) {
	fi, err := os.Lstat(dir)
	if os.IsNotExist(err) {
		return false, os.MkdirAll(dir, 0o755)
	}
	if err != nil {
		return false, err
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		if err := os.Remove(dir); err != nil {
			return false, err
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return false, err
		}
		return true, nil
	}
	if !fi.IsDir() {
		return false, fmt.Errorf("%s 已存在且不是目录", dir)
	}
	return false, nil
}

func verifyTree(dir string, e Entry) error {
	state, err := hashTree(dir)
	if err != nil {
		return fmt.Errorf("计算目录哈希失败: %w", err)
	}
	if state.Hash != e.TreeHash {
		return fmt.Errorf("内容与 lock 不一致（lock %s，实际 %s）；先运行 skills update", shortSHA(e.TreeHash), shortSHA(state.Hash))
	}
	return nil
}
