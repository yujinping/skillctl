package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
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
		temps = append(temps, d)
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

	results := make([]syncItem, 0, len(plan))
	failed := false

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

	for _, e := range plan {
		item := syncItem{Name: e.Name, Source: sourceOf(e), Action: "installed"}
		target := filepath.Join(installDir, e.Name)
		if *dry {
			item.Action = "planned"
			item.Detail = "将覆盖 " + target
			if fi, lerr := os.Lstat(target); lerr == nil && fi.Mode()&os.ModeSymlink != 0 {
				item.Detail = "将删除软链并写入真实目录: " + target
			}
			results = append(results, item)
			continue
		}

		var src string
		switch {
		case e.remote():
			tmp, terr := newTemp()
			if terr != nil {
				return fail(terr)
			}
			if err := g.archive(e.Repo, e.Commit, e.Path, tmp); err != nil {
				fmt.Fprintf(os.Stderr, "%s: %v\n", e.Name, err)
				item.Action = "error"
				item.Detail = err.Error()
				failed = true
				results = append(results, item)
				continue
			}
			if err := verifyTree(tmp, e); err != nil {
				fmt.Fprintf(os.Stderr, "%s: %v\n", e.Name, err)
				item.Action = "error"
				item.Detail = err.Error()
				failed = true
				results = append(results, item)
				continue
			}
			src = tmp
		case remoteMode:
			tmp, terr := newTemp()
			if terr != nil {
				return fail(terr)
			}
			if err := g.archive(repo, remoteCommit, e.Path, tmp); err != nil {
				fmt.Fprintf(os.Stderr, "%s: %v\n", e.Name, err)
				item.Action = "error"
				item.Detail = err.Error()
				failed = true
				results = append(results, item)
				continue
			}
			if e.builtin() {
				if err := verifyTree(tmp, e); err != nil {
					fmt.Fprintf(os.Stderr, "%s: %v\n", e.Name, err)
					item.Action = "error"
					item.Detail = err.Error()
					failed = true
					results = append(results, item)
					continue
				}
			}
			src = tmp
		default:
			src = a.dest(e.Name)
			if !isDir(src) {
				err := fmt.Errorf("源目录不存在: %s（先运行 skills update 修复 builtin，或检查 vendor 目录）", src)
				fmt.Fprintf(os.Stderr, "%s: %v\n", e.Name, err)
				item.Action = "error"
				item.Detail = err.Error()
				failed = true
				results = append(results, item)
				continue
			}
			if e.builtin() {
				if err := verifyTree(src, e); err != nil {
					fmt.Fprintf(os.Stderr, "%s: %v（先运行 skills update）\n", e.Name, err)
					item.Action = "error"
					item.Detail = err.Error()
					failed = true
					results = append(results, item)
					continue
				}
			}
		}

		if err := replaceDir(target, src); err != nil {
			fmt.Fprintf(os.Stderr, "%s: %v\n", e.Name, err)
			item.Action = "error"
			item.Detail = err.Error()
			failed = true
			results = append(results, item)
			continue
		}
		results = append(results, item)
	}

	if *jsonOut {
		printJSON(struct {
			Mode       string     `json:"mode"` // local | remote
			Repo       string     `json:"repo,omitempty"`
			Ref        string     `json:"ref,omitempty"`
			Commit     string     `json:"commit,omitempty"`
			InstallDir string     `json:"install_dir"`
			DryRun     bool       `json:"dry_run,omitempty"`
			Skills     []syncItem `json:"skills"`
		}{syncMode(remoteMode), repo, refVal, remoteCommit, installDir, *dry, results})
	} else {
		for _, r := range results {
			switch r.Action {
			case "planned":
				fmt.Printf("%s: 将安装（%s）%s\n", r.Name, r.Source, r.Detail)
			case "error":
				fmt.Printf("%s: 失败 %s\n", r.Name, r.Detail)
			default:
				fmt.Printf("%s: 已安装（%s）\n", r.Name, r.Source)
			}
		}
		if !*dry {
			fmt.Printf("\n共 %d 个技能，安装目录 %s\n", len(results), installDir)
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
