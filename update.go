package main

import (
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

func cmdUpdate(args []string) int {
	fs := flag.NewFlagSet("update", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	root, _ := commonFlags(fs)
	merge := fs.Bool("merge", false, "本地有改动时做三方合并")
	dry := fs.Bool("dry-run", false, "只显示计划，不改文件")
	to := fs.String("to", "", "更新到指定 ref / tag / commit")
	if !parseOrFail(fs, args) {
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

	idxs, unknown := a.selectEntries(fs.Args())
	if len(idxs) == 0 && len(unknown) == 0 {
		fmt.Println("lock 中没有登记任何技能（用 skillctl add 添加）")
		return 0
	}

	changed := false
	failed := false
	for _, i := range idxs {
		ok, ch := a.updateOne(i, *merge, *dry, *to, false)
		if !ok {
			failed = true
		}
		if ch {
			changed = true
		}
	}
	for _, n := range unknown {
		fmt.Fprintf(os.Stderr, "%s: 未在 lock 中\n", n)
	}
	if changed && !*dry {
		if err := a.saveLock(); err != nil {
			return fail(err)
		}
	}
	if failed || len(unknown) > 0 {
		return 1
	}
	return 0
}

func (a *app) updateOne(i int, merge, dry bool, to string, quiet bool) (ok bool, changed bool) {
	e := &a.lock.Skills[i]
	oldLabel := label(e.Commit, e.Tag)
	info := func(format string, args ...any) {
		if !quiet {
			fmt.Printf(format+"\n", args...)
		}
	}
	warnf := func(format string, args ...any) {
		if !quiet {
			fmt.Fprintf(os.Stderr, format+"\n", args...)
		}
	}

	ref := e.Ref
	if to != "" {
		ref = to
	}
	sha, _, err := a.git.lsRemote(e.Repo, ref)
	if err != nil {
		warnf("%s: %v", e.Name, err)
		return false, false
	}

	if sha == e.Commit {
		if a.pinnedDirty(*e) {
			info("%s: 已是最新 %s（本地有改动，保留）", e.Name, oldLabel)
		} else {
			info("%s: 已是最新 %s", e.Name, oldLabel)
		}
		return true, false
	}

	tag := ""
	if tags, terr := a.git.tags(e.Repo); terr == nil {
		tag = pickTag(tags[sha])
	}
	dirty := a.pinnedDirty(*e)
	if dry {
		suffix := ""
		if dirty {
			suffix = "（本地有改动，需 --merge）"
		}
		info("%s: 将更新 %s -> %s%s", e.Name, oldLabel, label(sha, tag), suffix)
		return true, false
	}
	if dirty && !merge {
		warnf("%s: 跳过，本地有改动（加 --merge 做三方合并）", e.Name)
		return false, false
	}

	dest := a.dest(e.Name)
	theirs, err := a.tempDir()
	if err != nil {
		return false, false
	}
	if err := a.git.archive(e.Repo, sha, e.Path, theirs); err != nil {
		warnf("%s: %v", e.Name, err)
		return false, false
	}
	srcState, err := hashTree(theirs)
	if err != nil {
		warnf("%s: 计算上游目录哈希失败: %v", e.Name, err)
		return false, false
	}

	if !dirty {
		a.preserveLocalOnly(e.Name, theirs)
		if err := replaceDir(dest, theirs); err != nil {
			warnf("%s: 替换目录失败: %v", e.Name, err)
			return false, false
		}
	} else {
		base, err := a.tempDir()
		if err != nil {
			return false, false
		}
		if err := a.git.archive(e.Repo, e.Commit, e.Path, base); err != nil {
			warnf("%s: 导出 pinned 版本失败: %v", e.Name, err)
			return false, false
		}
		ours, err := a.tempDir()
		if err != nil {
			return false, false
		}
		if err := copyTree(dest, ours); err != nil {
			warnf("%s: 读取本地目录失败: %v", e.Name, err)
			return false, false
		}
		merged, err := a.tempDir()
		if err != nil {
			return false, false
		}
		conflicts, err := merge3(base, ours, theirs, merged)
		if err != nil {
			warnf("%s: 三方合并失败: %v", e.Name, err)
			return false, false
		}
		if err := replaceDir(dest, merged); err != nil {
			warnf("%s: 写回合并结果失败: %v", e.Name, err)
			return false, false
		}
		if len(conflicts) > 0 {
			warnf("%s: 合并冲突 %d 个文件，已写入冲突标记，lock 未更新：", e.Name, len(conflicts))
			for _, f := range conflicts {
				warnf("  - %s", f)
			}
			return false, false
		}
	}

	e.Commit = sha
	e.Tag = tag
	e.TreeHash = srcState.Hash
	e.VendoredAt = nowUTC()
	info("%s: 已更新 %s -> %s（%d 文件）", e.Name, oldLabel, label(sha, tag), srcState.Files)
	return true, true
}

// preserveLocalOnly 把旧目录里不在新版本中的本地文件带进新版本，
// 避免 update/replaceDir 时把未纳入 git 的内容一起删掉。
func (a *app) preserveLocalOnly(name, stage string) {
	dest := a.dest(name)
	if !isDir(dest) {
		return
	}
	theirs, err := treeFileSet(stage)
	if err != nil {
		return
	}
	_ = filepath.WalkDir(dest, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		rel, relErr := filepath.Rel(dest, p)
		if relErr != nil {
			return nil
		}
		relSlash := filepath.ToSlash(rel)
		if theirs[relSlash] || ignoredName(d.Name()) {
			return nil
		}
		fi, statErr := os.Stat(p)
		if statErr != nil {
			return nil
		}
		dst := filepath.Join(stage, filepath.FromSlash(relSlash))
		if mkErr := os.MkdirAll(filepath.Dir(dst), 0o755); mkErr != nil {
			return nil
		}
		if cpErr := copyFile(p, dst, fi.Mode()); cpErr != nil {
			fmt.Fprintf(os.Stderr, "%s: 保留本地文件 %s 失败: %v\n", name, relSlash, cpErr)
		}
		return nil
	})
}

// merge3 在临时 git 仓库里做 base/ours/theirs 三方合并。
// 返回冲突文件列表；冲突时工作区保留冲突标记。
func merge3(baseDir, oursDir, theirsDir, workDir string) ([]string, error) {
	if _, err := runGit(workDir, "init", "-q"); err != nil {
		return nil, err
	}
	if err := copyTree(baseDir, workDir); err != nil {
		return nil, err
	}
	if err := gitCommitAll(workDir, "base"); err != nil {
		return nil, err
	}
	baseRev, err := runGit(workDir, "rev-parse", "HEAD")
	if err != nil {
		return nil, err
	}
	if _, err := runGit(workDir, "checkout", "-q", "-b", "local"); err != nil {
		return nil, err
	}
	if err := clearTree(workDir); err != nil {
		return nil, err
	}
	if err := copyTree(oursDir, workDir); err != nil {
		return nil, err
	}
	if err := gitCommitAll(workDir, "local"); err != nil {
		return nil, err
	}
	if _, err := runGit(workDir, "checkout", "-q", "--detach", baseRev); err != nil {
		return nil, err
	}
	if err := clearTree(workDir); err != nil {
		return nil, err
	}
	if err := copyTree(theirsDir, workDir); err != nil {
		return nil, err
	}
	if err := gitCommitAll(workDir, "theirs"); err != nil {
		return nil, err
	}
	if _, err := runGit(workDir, "branch", "-f", "theirs", "HEAD"); err != nil {
		return nil, err
	}
	if _, err := runGit(workDir, "checkout", "-q", "local"); err != nil {
		return nil, err
	}

	mergeErr := gitMerge(workDir, "theirs")
	out, _ := runGit(workDir, "diff", "--name-only", "--diff-filter=U", "--relative")
	conflicts := nonEmptyLines(out)
	if mergeErr != nil && len(conflicts) == 0 {
		return nil, mergeErr
	}
	return conflicts, nil
}

func gitIdentityArgs() []string {
	return []string{
		"-c", "user.name=skillctl",
		"-c", "user.email=skillctl@local",
		"-c", "commit.gpgsign=false",
	}
}

func gitCommitAll(dir, msg string) error {
	if _, err := runGit(dir, "add", "-A", "-f"); err != nil {
		return err
	}
	args := append(gitIdentityArgs(), "commit", "-q", "--allow-empty", "-m", msg)
	_, err := runGit(dir, args...)
	return err
}

func gitMerge(dir, branch string) error {
	args := append(gitIdentityArgs(), "merge", "--no-edit", branch)
	_, err := runGit(dir, args...)
	return err
}

func nonEmptyLines(s string) []string {
	var out []string
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			out = append(out, line)
		}
	}
	return out
}
