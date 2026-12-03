package main

import (
	"flag"
	"fmt"
	"os"
	"path"
	"strings"
)

// addRemote 判断本次 add 是否创建 registry 条目：默认远程，--vendor/--existing 回到仓库副本。
func addRemote(vendor, existing bool) bool {
	return !vendor && !existing
}

// cmdAdd 只登记技能：registry 条目只写 lock；vendor 条目才把副本写进仓库。
// 安装目录由 sync 负责，add 不碰。
func cmdAdd(args []string) int {
	fs := flag.NewFlagSet("add", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	root, _ := commonFlags(fs)
	repo := fs.String("repo", "", "上游仓库 URL（省略时从集合站索引解析）")
	ref := fs.String("ref", "", "上游 ref（默认用索引值，否则 main）")
	subPath := fs.String("path", "", "上游仓库内技能目录（默认用索引值，否则 skills/<技能>）")
	commitFlag := fs.String("commit", "", "pin 到指定 commit / tag（默认取 ref 的当前提交）")
	existing := fs.Bool("existing", false, "只登记现有目录，不下载、不覆盖（隐含 --vendor）")
	vendor := fs.Bool("vendor", false, "在仓库保存副本；默认从官方仓库直拉、不存副本")
	force := fs.Bool("force", false, "已登记时强制覆盖")
	registryFlag := fs.String("registry", "", "技能集合站索引地址（默认 config 的 [registry].index）")
	if !parseOrFail(fs, args) {
		return 2
	}
	if fs.NArg() != 1 {
		fmt.Fprintln(os.Stderr, "用法: skills add <技能> [--repo URL] [--registry URL] [--ref REF] [--path DIR] [--commit SHA] [--vendor] [--existing] [--force]")
		return 2
	}
	name := fs.Arg(0)
	if !nameRe.MatchString(name) {
		fmt.Fprintf(os.Stderr, "技能名 %q 不合法（只允许小写字母、数字、连字符）\n", name)
		return 2
	}

	a, err := newApp(*root)
	if err != nil {
		return fail(err)
	}
	defer a.close()

	idx, exists := a.lock.find(name)
	if exists && !*force {
		fmt.Fprintf(os.Stderr, "%s 已在 lock 中（用 --force 覆盖）\n", name)
		return 1
	}
	remote := addRemote(*vendor, *existing)
	if exists {
		oldRemote := a.lock.Skills[idx].remote()
		oldBuiltin := a.lock.Skills[idx].builtin()
		if oldBuiltin {
			return fail(fmt.Errorf("%s 是自建技能（builtin），不能用 add 改来源；直接改 skills/ 后跑 update", name))
		}
		if oldRemote != remote {
			return fail(fmt.Errorf("%s 已登记为另一种来源；vendor 转 registry 请用 skills update --migrate", name))
		}
	}

	if *repo == "" {
		cfg, _, cerr := loadConfig(a.root, "")
		if cerr != nil {
			return fail(cerr)
		}
		src := *registryFlag
		if src == "" {
			src = cfg.registryIndex()
		}
		reg, rerr := loadRegistryIndex(src, a.root)
		if rerr != nil {
			return fail(rerr)
		}
		skill, ok := reg.find(name)
		if !ok {
			return fail(fmt.Errorf("技能集合站索引里没有 %q", name))
		}
		*repo = skill.Repo
		if *ref == "" {
			*ref = skill.Ref
		}
		if *subPath == "" {
			*subPath = skill.Path
		}
	}
	if *repo == "" {
		fmt.Fprintln(os.Stderr, "缺少 --repo，或配置 [registry].index 并提供 --registry URL")
		return 2
	}
	*repo = expandHome(*repo)
	if *ref == "" {
		*ref = "main"
	}

	p := *subPath
	if p == "" {
		p = path.Join("skills", name)
	}
	p = path.Clean(p)
	if p == "." || p == ".." || path.IsAbs(p) || strings.HasPrefix(p, "../") {
		fmt.Fprintf(os.Stderr, "--path %q 不合法\n", *subPath)
		return 2
	}

	sha, _, err := a.git.lsRemote(*repo, *ref)
	if err != nil {
		return fail(err)
	}
	if *commitFlag != "" && *commitFlag != sha {
		pinned, _, perr := a.git.lsRemote(*repo, *commitFlag)
		if perr != nil {
			return fail(perr)
		}
		sha = pinned
	}
	tag := ""
	if tags, terr := a.git.tags(*repo); terr == nil {
		tag = pickTag(tags[sha])
	}

	tmp, err := a.tempDir()
	if err != nil {
		return fail(err)
	}
	if err := a.git.archive(*repo, sha, p, tmp); err != nil {
		return fail(err)
	}
	if err := validateSkillDir(tmp, name); err != nil {
		fmt.Fprintf(os.Stderr, "%s@%s 的 %s: %v\n", *repo, *ref, p, err)
		return 1
	}
	srcState, err := hashTree(tmp)
	if err != nil {
		return fail(err)
	}

	e := Entry{
		Name:     name,
		Path:     p,
		TreeHash: srcState.Hash,
	}
	dest := a.dest(name)
	if remote {
		e.Source = "registry"
		e.Repo = *repo
		e.Ref = *ref
		e.Commit = sha
		e.Tag = tag
		e.SyncedAt = nowUTC()
	} else {
		e.Source = ""
		e.Repo = *repo
		e.Ref = *ref
		e.Commit = sha
		e.Tag = tag
		e.VendoredAt = nowUTC()
		if *existing {
			if !isDir(dest) {
				fmt.Fprintf(os.Stderr, "%s 不存在，不能用 --existing\n", dest)
				return 1
			}
			if err := validateSkillDir(dest, name); err != nil {
				fmt.Fprintf(os.Stderr, "%s: %v\n", dest, err)
				return 1
			}
		} else if err := replaceDir(dest, tmp); err != nil {
			return fail(err)
		}
	}

	if exists {
		a.lock.Skills[idx] = e
	} else {
		a.lock.Skills = append(a.lock.Skills, e)
	}
	if err := a.saveLock(); err != nil {
		return fail(err)
	}
	if remote {
		fmt.Printf("%s: 已登记 registry %s -> %s（%d 文件，不存仓库副本；sync 时安装）\n", name, label(sha, tag), p, srcState.Files)
	} else {
		verb := "已收录 vendor"
		if *existing {
			verb = "已登记 vendor（保留本地目录）"
		}
		fmt.Printf("%s: %s %s -> %s（%d 文件；sync 时安装）\n", name, verb, label(sha, tag), dest, srcState.Files)
	}
	return 0
}
