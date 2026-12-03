package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

var errUpdateCancelled = errors.New("已取消")

// cmdUpdate 刷新 skills.lock.json：重建 builtin 条目、更新 registry pin、更新 vendor 仓库副本。
// 它不碰安装目录；部署由 sync 负责。
func cmdUpdate(args []string) int {
	fs := flag.NewFlagSet("update", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	root, jsonOut := commonFlags(fs)
	merge := fs.Bool("merge", false, "vendor 本地有改动时做三方合并")
	dry := fs.Bool("dry-run", false, "只显示计划，不改文件")
	to := fs.String("to", "", "本次更新到指定 ref / tag / commit")
	migrate := fs.Bool("migrate", false, "把 vendor 条目转成 registry，并删除仓库副本（需确认）")
	yes := fs.Bool("yes", false, "迁移时跳过确认")
	check := fs.Bool("check", false, "只检查 lock 是否需要更新；有变化退出 1（不写文件）")
	jobsFlag := fs.Int("jobs", 0, "并发数（默认自动，1~9）")
	if !parseOrFail(fs, args) {
		return 2
	}

	a, err := newApp(*root)
	if err != nil {
		return fail(err)
	}
	defer a.close()

	noWrite := *dry || *check
	changed := false
	failed := false
	quiet := *jsonOut

	// 每次 update 都对账 skills/ 与 lock 里的 builtin 条目：
	// 新目录自动登记、内容变更刷新 hash、目录已删除的条目自动移除。
	// （vendor/registry 目录只标记为“存在”，由各自逻辑维护。）
	var added, updatedBuiltin, removed int
	var skipped []string
	var berr error
	added, updatedBuiltin, removed, skipped, berr = a.rebuildBuiltin()
	if berr != nil {
		return fail(berr)
	}
	if len(skipped) > 0 && !quiet {
		sort.Strings(skipped)
		fmt.Fprintf(os.Stderr, "跳过 %d 个空目录/无效技能（缺少 SKILL.md 或 frontmatter 不合法）: %s\n", len(skipped), strings.Join(skipped, ", "))
	}
	if added+updatedBuiltin+removed > 0 {
		changed = true
		if !quiet {
			fmt.Printf("builtin: +%d ~%d -%d\n", added, updatedBuiltin, removed)
		}
	}

	idxs, unknown := a.selectEntries(fs.Args())
	if len(idxs) == 0 && len(unknown) == 0 {
		// lock 可能刚被 builtin 对账清空（删掉最后一个自建技能），改动仍要落盘。
		wrote := changed && !noWrite
		if wrote {
			if err := a.saveLock(); err != nil {
				return fail(err)
			}
		}
		if *jsonOut {
			printJSON(struct {
				Root     string `json:"root"`
				Changed  bool   `json:"changed"`
				BuiltinA int    `json:"builtin_added,omitempty"`
				BuiltinU int    `json:"builtin_updated,omitempty"`
				BuiltinD int    `json:"builtin_removed,omitempty"`
				Check    bool   `json:"check,omitempty"`
				DryRun   bool   `json:"dry_run,omitempty"`
			}{a.root, changed, added, updatedBuiltin, removed, *check, *dry})
		} else {
			fmt.Println("lock 中没有登记任何技能")
			if wrote {
				fmt.Printf("lock 已更新，记得提交并推送：git add %s skills/ && git commit -m \"更新技能\" && git push\n", lockFileName)
			}
		}
		if *check && changed {
			return 1
		}
		return 0
	}

	migrated := 0
	if *migrate {
		n, merr := a.migrateVendors(idxs, noWrite, *yes, quiet)
		if merr != nil {
			if errors.Is(merr, errUpdateCancelled) {
				fmt.Println("已取消")
				return 0
			}
			return fail(merr)
		}
		migrated = n
		if n > 0 {
			changed = true
		}
	}

	// 只有 registry / vendor 条目需要访问上游；builtin 在上一步已重建完。
	progressTotal := 0
	for _, i := range idxs {
		if !a.lock.Skills[i].builtin() {
			progressTotal++
		}
	}
	if !quiet {
		fmt.Printf("仓库: %s\n", a.root)
	}

	jobs := resolveJobs(*jobsFlag, progressTotal)
	sem := make(chan struct{}, jobs)
	var wg sync.WaitGroup
	var mu sync.Mutex
	progress := 0
	for _, i := range idxs {
		if a.lock.Skills[i].builtin() {
			continue
		}
		progress++
		wg.Add(1)
		sem <- struct{}{}
		if !quiet {
			e := a.lock.Skills[i]
			fmt.Fprintf(os.Stderr, "[%d/%d] %s（%s）\n", progress, progressTotal, e.Name, sourceOf(e))
		}
		go func(i int) {
			defer wg.Done()
			defer func() { <-sem }()
			e := &a.lock.Skills[i]
			var ch bool
			var uerr error
			if e.remote() {
				ch, uerr = a.updateRegistry(e, *to, noWrite, quiet)
			} else {
				ch, uerr = a.updateVendor(e, *merge, *to, noWrite, quiet)
			}
			mu.Lock()
			if uerr != nil {
				fmt.Fprintf(os.Stderr, "%s: %v\n", e.Name, uerr)
				failed = true
			} else if ch {
				changed = true
			}
			mu.Unlock()
		}(i)
	}
	wg.Wait()

	if changed && !noWrite {
		if err := a.saveLock(); err != nil {
			return fail(err)
		}
	}

	if *jsonOut {
		printJSON(struct {
			Root     string `json:"root"`
			Changed  bool   `json:"changed"`
			BuiltinA int    `json:"builtin_added,omitempty"`
			BuiltinU int    `json:"builtin_updated,omitempty"`
			BuiltinD int    `json:"builtin_removed,omitempty"`
			Migrated int    `json:"migrated,omitempty"`
			Check    bool   `json:"check,omitempty"`
			DryRun   bool   `json:"dry_run,omitempty"`
		}{a.root, changed, added, updatedBuiltin, removed, migrated, *check, *dry})
	} else if *check {
		if changed {
			fmt.Println("lock 需要更新（退出 1）")
		} else {
			fmt.Println("lock 已是最新")
		}
	} else if *dry {
		if changed {
			fmt.Println("以上为计划，未写文件")
		} else {
			fmt.Println("没有需要更新的内容")
		}
	} else if !failed {
		if changed {
			fmt.Printf("lock 已更新，记得提交并推送：git add %s skills/ && git commit -m \"更新技能\" && git push\n", lockFileName)
		} else {
			fmt.Println("lock 没有变化")
		}
	}

	if failed {
		if *check {
			return 2
		}
		return 1
	}
	if *check && changed {
		return 1
	}
	if len(unknown) > 0 {
		for _, n := range unknown {
			fmt.Fprintf(os.Stderr, "%s: 未在 lock 中\n", n)
		}
		return 1
	}
	return 0
}

// rebuildBuiltin 扫描仓库里的 skills/，把自建技能登记/刷新/移除到 lock。
// 没有有效 SKILL.md 的目录不登记；若它原本是 builtin，条目一并移除。
// vendor 目录（已有 vendor 条目）不动；registry 条目不处理。
func (a *app) rebuildBuiltin() (added, updated, removed int, skipped []string, err error) {
	skillsRoot := filepath.Join(a.root, "skills")
	entries, rerr := os.ReadDir(skillsRoot)
	if rerr != nil {
		if os.IsNotExist(rerr) {
			// 没有 skills/ 目录（例如只签出 lock 的消费仓库）：不碰 builtin。
			return 0, 0, 0, nil, nil
		}
		return 0, 0, 0, nil, fmt.Errorf("读取 skills/ 失败: %w", rerr)
	}
	// skills/ 存在但为空，说明最后一个自建技能也被删了（git 不保存空目录，
	// 所以空目录不可能是“只签出 lock”的仓库造成的），照常移除 builtin 条目。

	seen := map[string]bool{}
	{
		for _, de := range entries {
			if !de.IsDir() || strings.HasPrefix(de.Name(), ".") {
				continue
			}
			name := de.Name()
			if !nameRe.MatchString(name) {
				continue
			}
			i, ok := a.lock.find(name)
			if ok && !a.lock.Skills[i].builtin() {
				// vendor / registry 的目录由各自逻辑维护，update 不校验也不改。
				seen[name] = true
				continue
			}
			dir := a.dest(name)
			if !isFile(filepath.Join(dir, "SKILL.md")) {
				// 空目录 / 还没写 SKILL.md：既可能是草稿，也可能是删剩的壳。
				// 不登记；若之前登记过，下面会按“已删除”移除。
				skipped = append(skipped, name)
				continue
			}
			if verr := validateSkillDir(dir, name); verr != nil {
				skipped = append(skipped, name)
				continue
			}
			state, herr := hashTree(dir)
			if herr != nil {
				return 0, 0, 0, skipped, fmt.Errorf("%s: 计算目录哈希失败: %w", name, herr)
			}
			seen[name] = true
			if !ok {
				a.lock.Skills = append(a.lock.Skills, Entry{
					Name:     name,
					Source:   "builtin",
					Path:     "skills/" + name,
					TreeHash: state.Hash,
					SyncedAt: nowUTC(),
				})
				added++
				continue
			}
			e := &a.lock.Skills[i]
			if e.Path != "skills/"+name || e.TreeHash != state.Hash {
				e.Path = "skills/" + name
				e.TreeHash = state.Hash
				e.SyncedAt = nowUTC()
				updated++
			}
		}
	}

	kept := a.lock.Skills[:0]
	for _, e := range a.lock.Skills {
		if e.builtin() && !seen[e.Name] {
			removed++
			continue
		}
		kept = append(kept, e)
	}
	a.lock.Skills = kept
	return added, updated, removed, skipped, nil
}

func (a *app) updateRegistry(e *Entry, to string, dry, quiet bool) (bool, error) {
	oldLabel := label(e.Commit, e.Tag)
	ref := e.Ref
	if to != "" {
		ref = to
	}
	sha, _, err := a.git.lsRemote(e.Repo, ref)
	if err != nil {
		return false, err
	}
	if sha == e.Commit {
		return false, nil
	}
	tag := ""
	if tags, terr := a.git.tags(e.Repo); terr == nil {
		tag = pickTag(tags[sha])
	}
	tmp, err := a.tempDir()
	if err != nil {
		return false, err
	}
	if err := a.git.archive(e.Repo, sha, e.Path, tmp); err != nil {
		return false, err
	}
	state, err := hashTree(tmp)
	if err != nil {
		return false, err
	}
	if dry {
		if !quiet {
			fmt.Printf("%s: registry %s -> %s（sync 时安装）\n", e.Name, oldLabel, label(sha, tag))
		}
		return true, nil
	}
	e.Commit = sha
	e.Tag = tag
	e.TreeHash = state.Hash
	e.SyncedAt = nowUTC()
	if !quiet {
		fmt.Printf("%s: registry %s -> %s（%d 文件；sync 时安装）\n", e.Name, oldLabel, label(sha, tag), state.Files)
	}
	return true, nil
}

func (a *app) updateVendor(e *Entry, merge bool, to string, dry, quiet bool) (bool, error) {
	dest := a.dest(e.Name)
	if !isDir(dest) {
		return false, fmt.Errorf("目录缺失: %s（从 git 恢复，或用 update --migrate 转 registry）", dest)
	}
	oldLabel := label(e.Commit, e.Tag)
	ref := e.Ref
	if to != "" {
		ref = to
	}
	sha, _, err := a.git.lsRemote(e.Repo, ref)
	if err != nil {
		return false, err
	}
	if sha == e.Commit {
		if a.pinnedDirty(*e) && !quiet {
			fmt.Printf("%s: 已是最新 %s（本地有改动）\n", e.Name, oldLabel)
		}
		return false, nil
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
		if !quiet {
			fmt.Printf("%s: vendor 将更新 %s -> %s%s\n", e.Name, oldLabel, label(sha, tag), suffix)
		}
		return true, nil
	}
	if dirty && !merge {
		return false, fmt.Errorf("本地有改动，跳过（加 --merge 做三方合并）")
	}

	theirs, err := a.tempDir()
	if err != nil {
		return false, err
	}
	if err := a.git.archive(e.Repo, sha, e.Path, theirs); err != nil {
		return false, err
	}
	state, err := hashTree(theirs)
	if err != nil {
		return false, err
	}
	if !dirty {
		a.preserveLocalOnly(*e, theirs)
		if err := replaceDir(dest, theirs); err != nil {
			return false, err
		}
	} else {
		base, err := a.tempDir()
		if err != nil {
			return false, err
		}
		if err := a.git.archive(e.Repo, e.Commit, e.Path, base); err != nil {
			return false, err
		}
		ours, err := a.tempDir()
		if err != nil {
			return false, err
		}
		if err := copyTree(dest, ours); err != nil {
			return false, err
		}
		merged, err := a.tempDir()
		if err != nil {
			return false, err
		}
		conflicts, err := merge3(base, ours, theirs, merged)
		if err != nil {
			return false, err
		}
		if err := replaceDir(dest, merged); err != nil {
			return false, err
		}
		if len(conflicts) > 0 {
			return false, fmt.Errorf("合并冲突 %d 个文件，已写入冲突标记，lock 未更新: %s", len(conflicts), strings.Join(conflicts, ", "))
		}
	}
	e.Commit = sha
	e.Tag = tag
	e.TreeHash = state.Hash
	e.VendoredAt = nowUTC()
	if !quiet {
		fmt.Printf("%s: vendor %s -> %s（%d 文件；sync 时安装）\n", e.Name, oldLabel, label(sha, tag), state.Files)
	}
	return true, nil
}

// migrateVendors 把 vendor 条目改为 registry，并删除仓库副本；安装目录由 sync 重建。
func (a *app) migrateVendors(idxs []int, dry, yes, quiet bool) (int, error) {
	var targets []int
	for _, i := range idxs {
		if a.lock.Skills[i].vendor() {
			targets = append(targets, i)
		}
	}
	if len(targets) == 0 {
		return 0, nil
	}
	if dry {
		for _, i := range targets {
			e := a.lock.Skills[i]
			if !quiet {
				fmt.Printf("%s: 将转 registry，删除 skills/%s\n", e.Name, e.Name)
			}
		}
		return len(targets), nil
	}
	if !yes {
		ok, cerr := confirm(fmt.Sprintf("将把 %d 个 vendor 技能改为 registry，并删除仓库副本；继续？", len(targets)))
		if cerr != nil {
			return 0, cerr
		}
		if !ok {
			return 0, errUpdateCancelled
		}
	}
	for _, i := range targets {
		e := &a.lock.Skills[i]
		if isDir(a.dest(e.Name)) {
			if err := os.RemoveAll(a.dest(e.Name)); err != nil {
				return 0, fmt.Errorf("%s: 删除仓库副本失败: %w", e.Name, err)
			}
		}
		e.Source = "registry"
		e.VendoredAt = ""
		e.SyncedAt = nowUTC()
		if !quiet {
			fmt.Printf("%s: 已转 registry（仓库副本已删除）\n", e.Name)
		}
	}
	return len(targets), nil
}

func confirm(prompt string) (bool, error) {
	fmt.Fprintf(os.Stderr, "%s [y/N] ", prompt)
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil && line == "" {
		return false, fmt.Errorf("未获得确认（非交互环境请加 --yes）")
	}
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "y", "yes", "是", "好":
		return true, nil
	}
	return false, nil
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
		"-c", "user.name=skills",
		"-c", "user.email=skills@local",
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
