package main

import (
	"flag"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
)

func cmdAdd(args []string) int {
	fs := flag.NewFlagSet("add", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	root, _ := commonFlags(fs)
	repo := fs.String("repo", "", "上游仓库 URL")
	ref := fs.String("ref", "main", "上游 ref（分支 / tag / commit）")
	subPath := fs.String("path", "", "上游仓库内技能目录（默认 skills/<技能>）")
	commitFlag := fs.String("commit", "", "pin 到指定 commit / tag（默认取 --ref 的当前提交）")
	existing := fs.Bool("existing", false, "只登记现有目录，不下载、不覆盖")
	force := fs.Bool("force", false, "已登记时强制覆盖")
	if !parseOrFail(fs, args) {
		return 2
	}
	if fs.NArg() != 1 {
		fmt.Fprintln(os.Stderr, "用法: skillctl add <技能> --repo URL [--ref main] [--commit SHA] [--path DIR] [--existing] [--force]")
		return 2
	}
	name := fs.Arg(0)
	if !nameRe.MatchString(name) {
		fmt.Fprintf(os.Stderr, "技能名 %q 不合法（只允许小写字母、数字、连字符）\n", name)
		return 2
	}
	if *repo == "" {
		fmt.Fprintln(os.Stderr, "缺少 --repo")
		return 2
	}

	a, err := newApp(*root)
	if err != nil {
		return fail(err)
	}
	defer a.close()
	if err := a.requireRepo(); err != nil {
		return fail(err)
	}

	idx, exists := a.lock.find(name)
	if exists && !*force {
		fmt.Fprintf(os.Stderr, "%s 已在 lock 中（用 --force 覆盖）\n", name)
		return 1
	}

	p := *subPath
	if p == "" {
		p = path.Join("skills", name)
	}
	p = strings.Trim(p, "/")
	if p == "" || filepath.IsAbs(p) || p == ".." || strings.HasPrefix(p, "../") {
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
	if !isFile(filepath.Join(tmp, "SKILL.md")) {
		fmt.Fprintf(os.Stderr, "%s@%s 的 %s 下没有 SKILL.md\n", *repo, *ref, p)
		return 1
	}
	srcState, err := hashTree(tmp)
	if err != nil {
		return fail(err)
	}

	dest := a.dest(name)
	if *existing {
		if !isDir(dest) {
			fmt.Fprintf(os.Stderr, "%s 不存在，不能用 --existing\n", dest)
			return 1
		}
	} else {
		if err := replaceDir(dest, tmp); err != nil {
			return fail(err)
		}
	}

	e := Entry{
		Name:       name,
		Repo:       *repo,
		Ref:        *ref,
		Commit:     sha,
		Tag:        tag,
		Path:       p,
		TreeHash:   srcState.Hash,
		VendoredAt: nowUTC(),
	}
	if exists {
		a.lock.Skills[idx] = e
	} else {
		a.lock.Skills = append(a.lock.Skills, e)
	}
	if err := a.saveLock(); err != nil {
		return fail(err)
	}
	verb := "已收录"
	if *existing {
		verb = "已登记（保留本地目录）"
	}
	fmt.Printf("%s: %s %s -> %s（%d 文件）\n", name, verb, label(sha, tag), dest, srcState.Files)
	return 0
}
