package main

import (
	"bufio"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"golang.org/x/term"
)

// pushTries 是推送被远端拒绝后“自动变基再试”的最大轮数。
// 轮数为 1 时退化成只推一次、不自动并线。
const pushTries = 3

// changeItem 是一个技能目录（或 lock 文件）在 git 工作区里的变更汇总。
type changeItem struct {
	Name  string `json:"name"`
	Files int    `json:"files"`
}

// gitPlan 描述仓库里待提交的技能变更。只覆盖 skills/ 与 skills.lock.json，
// 其余文件不纳入自动提交，只在计划里提示。
type gitPlan struct {
	Added    []changeItem `json:"added"`
	Deleted  []changeItem `json:"deleted"`
	Modified []changeItem `json:"modified"`
	Lock     bool         `json:"lock"`
	Other    []string     `json:"other,omitempty"`
	Upstream string       `json:"upstream,omitempty"`
	Ahead    int          `json:"ahead,omitempty"`
	Behind   int          `json:"behind,omitempty"`
}

func (p gitPlan) empty() bool {
	return len(p.Added) == 0 && len(p.Deleted) == 0 && len(p.Modified) == 0 && !p.Lock
}

func (p gitPlan) counts() (a, d, m int) {
	return len(p.Added), len(p.Deleted), len(p.Modified)
}

// cmdCommit 把 skills/ 下的本地变更提交（可选推送），默认需要确认。
func cmdCommit(args []string) int {
	fs := flag.NewFlagSet("commit", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	root, jsonOut := commonFlags(fs)
	push := fs.Bool("push", false, "提交后推送到当前分支的上游")
	yes := fs.Bool("yes", false, "跳过确认")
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

	plan, sha, pushed, err := commitSkills(a, *push, *yes, *jsonOut)
	if err != nil {
		return fail(err)
	}
	if *jsonOut {
		printJSON(struct {
			Root   string  `json:"root"`
			Plan   gitPlan `json:"plan"`
			Commit string  `json:"commit,omitempty"`
			Pushed bool    `json:"pushed,omitempty"`
		}{a.root, plan, sha, pushed})
		return 0
	}
	if sha == "" {
		switch {
		case pushed:
			fmt.Printf("已推送 %d 个提交\n", plan.Ahead)
		case plan.empty() && plan.Ahead == 0 && plan.Behind == 0:
			fmt.Println("skills/ 无变更，未提交")
		case plan.empty() && plan.Ahead > 0:
			fmt.Printf("工作区无变更；有 %d 个提交未推送，加 --push 推送\n", plan.Ahead)
		default:
			fmt.Println("已取消")
		}
		return 0
	}
	fmt.Printf("已提交 %s", sha)
	if pushed {
		fmt.Println("，已推送")
	} else {
		fmt.Println("，未推送（加 --push 推送）")
	}
	return 0
}

// interactiveGit 在交互终端里把“提交、推送”逐步问出来。用户拒绝时只提示，不报错。
func interactiveGit(a *app) error {
	p, err := collectGitPlan(a.root)
	if err != nil || (p.empty() && p.Ahead == 0) {
		return nil
	}
	if !p.empty() {
		ad, del, md := p.counts()
		if promptYes(fmt.Sprintf("发现技能变更（+%d -%d ~%d），提交？", ad, del, md)) {
			_, sha, _, cerr := commitSkills(a, false, true, true)
			if cerr != nil {
				return cerr
			}
			if sha != "" {
				fmt.Printf("已提交 %s\n", sha)
			}
		} else {
			fmt.Println("提示: 未提交，可稍后运行 skillctl commit --push")
		}
	}
	p, err = collectGitPlan(a.root)
	if err != nil || p.Ahead == 0 {
		return nil
	}
	if promptYes(fmt.Sprintf("推送 %d 个提交到 %s？", p.Ahead, p.Upstream)) {
		rebased, err := pushWithRebase(a.root, pushTries)
		if err != nil {
			return fmt.Errorf("推送失败: %w", err)
		}
		if rebased {
			if sha, serr := gitOutput(a.root, "rev-parse", "--short", "HEAD"); serr == nil {
				fmt.Printf("已推送（变基后提交 %s）\n", strings.TrimSpace(sha))
			}
		} else {
			fmt.Println("已推送")
		}
	} else {
		fmt.Printf("提示: 有 %d 个提交未推送，可稍后运行 skillctl commit --push\n", p.Ahead)
	}
	return nil
}

// commitSkills 收集计划、确认、提交并可选推送。
// 返回 plan、提交后的短 sha（未提交为空）、是否推送。
func commitSkills(a *app, push, yes, quiet bool) (gitPlan, string, bool, error) {
	var plan gitPlan
	if _, err := gitOutput(a.root, "rev-parse", "--git-dir"); err != nil {
		return plan, "", false, fmt.Errorf("%s 不是 git 仓库", a.root)
	}
	if err := ensureNoOperation(a.root); err != nil {
		return plan, "", false, err
	}
	if err := ensureNoConflicts(a.root); err != nil {
		return plan, "", false, err
	}
	plan, err := collectGitPlan(a.root)
	if err != nil {
		return plan, "", false, err
	}
	if len(plan.Deleted) > 0 {
		pruned := false
		for _, it := range plan.Deleted {
			if a.unpin(it.Name) {
				pruned = true
			}
		}
		if pruned {
			if err := a.saveLock(); err != nil {
				return plan, "", false, err
			}
			plan.Lock = true
		}
	}
	if !quiet {
		printGitPlan(plan)
	}
	if plan.empty() {
		if plan.Ahead > 0 && push {
			if !yes {
				ok, cerr := confirm(fmt.Sprintf("推送 %d 个提交到 %s？", plan.Ahead, plan.Upstream))
				if cerr != nil {
					return plan, "", false, cerr
				}
				if !ok {
					return plan, "", false, nil
				}
			}
			if _, err := pushWithRebase(a.root, pushTries); err != nil {
				return plan, "", false, fmt.Errorf("推送失败: %w", err)
			}
			return plan, "", true, nil
		}
		return plan, "", false, nil
	}
	if !yes {
		text := "提交这些变更？"
		if push {
			text = "提交并推送这些变更？"
		}
		ok, cerr := confirm(text)
		if cerr != nil {
			return plan, "", false, cerr
		}
		if !ok {
			return plan, "", false, nil
		}
	}

	upstream := ""
	if push {
		out, uerr := gitOutput(a.root, "rev-parse", "--abbrev-ref", "--symbolic-full-name", "@{u}")
		upstream = strings.TrimSpace(out)
		if uerr != nil || upstream == "" {
			return plan, "", false, fmt.Errorf("当前分支没有上游，先执行 git push -u")
		}
	}

	if _, err := gitOutput(a.root, "add", "-A", "--", "skills"); err != nil {
		return plan, "", false, fmt.Errorf("git add 失败: %w", err)
	}
	// lock 可能不存在（仓库还没登记过上游），此时 pathspec 不匹配是正常的。
	if _, err := gitOutput(a.root, "add", "-A", "--", "skills.lock.json"); err != nil && isFile(filepath.Join(a.root, "skills.lock.json")) {
		return plan, "", false, fmt.Errorf("git add skills.lock.json 失败: %w", err)
	}
	args := []string{"commit", "-m", plan.subject(), "-m", plan.body()}
	if _, err := gitOutput(a.root, args...); err != nil {
		return plan, "", false, fmt.Errorf("git commit 失败: %w", err)
	}
	sha, _ := gitOutput(a.root, "rev-parse", "--short", "HEAD")
	sha = strings.TrimSpace(sha)
	if push {
		rebased, err := pushWithRebase(a.root, pushTries)
		if err != nil {
			return plan, sha, false, fmt.Errorf("已本地提交 %s，但推送失败: %w", sha, err)
		}
		if rebased {
			// 变基改写了刚提交的提交号，对外报告真实的那一个。
			if out, rerr := gitOutput(a.root, "rev-parse", "--short", "HEAD"); rerr == nil {
				sha = strings.TrimSpace(out)
			}
		}
		return plan, sha, true, nil
	}
	return plan, sha, false, nil
}

// collectGitPlan 解析 git status，按技能目录归并。
func collectGitPlan(root string) (gitPlan, error) {
	plan := gitPlan{}
	out, err := gitOutput(root, "status", "--porcelain=v1", "-z", "--untracked-files=all")
	if err != nil {
		return plan, fmt.Errorf("读取 git 状态失败: %w", err)
	}
	entries := strings.Split(out, "\x00")
	names := map[string]map[string]bool{}
	files := map[string]map[string]int{}
	mark := func(kind, name string) {
		if names[kind] == nil {
			names[kind] = map[string]bool{}
			files[kind] = map[string]int{}
		}
		names[kind][name] = true
		files[kind][name]++
	}
	for i := 0; i < len(entries); i++ {
		e := entries[i]
		if len(e) < 4 {
			continue
		}
		x, y := e[0], e[1]
		if x == 'R' || x == 'C' {
			// 重命名/复制条目后面跟一个原始路径，跳过。
			i++
		}
		path := filepath.ToSlash(strings.TrimPrefix(e[3:], "./"))
		if path == "skills.lock.json" {
			plan.Lock = true
			continue
		}
		if !strings.HasPrefix(path, "skills/") {
			plan.Other = append(plan.Other, path)
			continue
		}
		name := strings.SplitN(strings.TrimPrefix(path, "skills/"), "/", 2)[0]
		if name == "" {
			continue
		}
		switch {
		case x == '?' || x == 'A' || y == 'A':
			mark("added", name)
		case x == 'D' || y == 'D':
			mark("deleted", name)
		default:
			mark("modified", name)
		}
	}
	mk := func(kind string) []changeItem {
		list := make([]string, 0, len(names[kind]))
		for n := range names[kind] {
			list = append(list, n)
		}
		sort.Strings(list)
		items := make([]changeItem, 0, len(list))
		for _, n := range list {
			items = append(items, changeItem{Name: n, Files: files[kind][n]})
		}
		return items
	}
	plan.Added = mk("added")
	plan.Deleted = mk("deleted")
	plan.Modified = mk("modified")
	plan.Upstream, plan.Ahead, plan.Behind = upstreamState(root)
	return plan, nil
}

// upstreamState 返回当前分支的上游名、领先/落后提交数；没有上游时都为空/0。
func upstreamState(root string) (upstream string, ahead, behind int) {
	out, err := gitOutput(root, "rev-parse", "--abbrev-ref", "--symbolic-full-name", "@{u}")
	if err != nil {
		return "", 0, 0
	}
	upstream = strings.TrimSpace(out)
	if out, err := gitOutput(root, "rev-list", "--count", "@{u}..HEAD"); err == nil {
		ahead, _ = strconv.Atoi(strings.TrimSpace(out))
	}
	if out, err := gitOutput(root, "rev-list", "--count", "HEAD..@{u}"); err == nil {
		behind, _ = strconv.Atoi(strings.TrimSpace(out))
	}
	return upstream, ahead, behind
}

func (p gitPlan) subject() string {
	a, d, m := p.counts()
	return fmt.Sprintf("chore(skills): 同步本机技能变更（+%d -%d ~%d）", a, d, m)
}

func (p gitPlan) body() string {
	var b strings.Builder
	write := func(label string, items []changeItem) {
		if len(items) == 0 {
			return
		}
		names := make([]string, 0, len(items))
		for _, it := range items {
			names = append(names, it.Name)
		}
		fmt.Fprintf(&b, "%s: %s\n", label, strings.Join(names, ", "))
	}
	write("新增", p.Added)
	write("删除", p.Deleted)
	write("修改", p.Modified)
	if p.Lock {
		b.WriteString("lock: skills.lock.json 已更新\n")
	}
	b.WriteString("\n由 skillctl commit 生成。")
	return b.String()
}

func printGitPlan(p gitPlan) {
	if p.empty() {
		if len(p.Other) > 0 {
			fmt.Printf("skills/ 无变更（其他文件有变更，不纳入提交：%d 个）\n", len(p.Other))
		}
		if p.Ahead > 0 {
			fmt.Printf("当前分支有 %d 个提交未推送（%s）\n", p.Ahead, p.Upstream)
		}
		if p.Behind > 0 {
			fmt.Printf("当前分支落后上游 %d 个提交，推送时会自动变基\n", p.Behind)
		}
		return
	}
	fmt.Println("将提交以下技能变更：")
	show := func(label string, items []changeItem) {
		if len(items) == 0 {
			return
		}
		parts := make([]string, 0, len(items))
		for _, it := range items {
			parts = append(parts, fmt.Sprintf("%s（%d 文件）", it.Name, it.Files))
		}
		fmt.Printf("  %s %d: %s\n", label, len(items), strings.Join(parts, ", "))
	}
	show("新增", p.Added)
	show("删除", p.Deleted)
	show("修改", p.Modified)
	if p.Lock {
		fmt.Println("  lock: skills.lock.json")
	}
	if len(p.Other) > 0 {
		fmt.Printf("未纳入提交: %d 个其他文件（如 %s）\n", len(p.Other), p.Other[0])
	}
	if p.Ahead > 0 {
		fmt.Printf("另: 有 %d 个提交未推送（%s）\n", p.Ahead, p.Upstream)
	}
	if p.Behind > 0 {
		fmt.Printf("另: 落后上游 %d 个提交，推送时会自动变基\n", p.Behind)
	}
}

// interactive 判断当前是否处在可交互的终端里。
func interactive() bool {
	return term.IsTerminal(int(os.Stdin.Fd()))
}

// promptYes 问一个 y/N 问题；读不到输入（如管道结束）按“否”处理。
func promptYes(prompt string) bool {
	fmt.Printf("%s [y/N] ", prompt)
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil && line == "" {
		fmt.Println()
		return false
	}
	line = strings.ToLower(strings.TrimSpace(line))
	fmt.Println()
	return line == "y" || line == "yes"
}

func confirm(prompt string) (bool, error) {
	fmt.Printf("%s [y/N] ", prompt)
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil {
		return false, fmt.Errorf("未获得确认（非交互环境请加 --yes）")
	}
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "y", "yes", "是", "好":
		return true, nil
	}
	return false, nil
}

// ensureNoOperation 拒绝在未完成的合并/变基/拣选过程中提交。
func ensureNoOperation(root string) error {
	gitDir, err := gitOutput(root, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return err
	}
	gitDir = strings.TrimSpace(gitDir)
	markers := []string{"MERGE_HEAD", "CHERRY_PICK_HEAD", "REVERT_HEAD", "rebase-merge", "rebase-apply"}
	for _, m := range markers {
		if _, err := os.Stat(filepath.Join(gitDir, m)); err == nil {
			return fmt.Errorf("仓库正处于合并/变基/拣选过程中，先处理完再提交")
		}
	}
	return nil
}

func ensureNoConflicts(root string) error {
	out, err := gitOutput(root, "ls-files", "-u")
	if err != nil {
		return err
	}
	if strings.TrimSpace(out) != "" {
		return fmt.Errorf("仓库有未解决的冲突，先处理完再提交")
	}
	return nil
}

// pushWithRebase 推送当前分支；远端已有新提交（非快进被拒）时自动 fetch + 变基到
// 上游后重试，最多 tries 轮。认证失败、保护分支、hook 拒绝等与并线无关的失败不重试。
// 变基后的提示写 stderr，保持 --json 的 stdout 干净。
func pushWithRebase(root string, tries int) (rebased bool, err error) {
	var lastErr error
	for i := 0; i < tries; i++ {
		if _, perr := gitOutput(root, "push"); perr == nil {
			return rebased, nil
		} else {
			lastErr = perr
		}
		if _, _, behind := fetchAndCount(root); behind == 0 {
			// 不是“远端有新提交”，变基解决不了，把原始报错交回去。
			return rebased, lastErr
		} else if rerr := rebaseOntoUpstream(root); rerr != nil {
			return rebased, rerr
		} else {
			rebased = true
			fmt.Fprintf(os.Stderr, "提示: 远端有 %d 个新提交，已自动变基到上游后重试\n", behind)
		}
	}
	return rebased, lastErr
}

// fetchAndCount 拉取上游引用并返回（上游名、领先、落后）。
func fetchAndCount(root string) (upstream string, ahead, behind int) {
	upstream, _, _ = upstreamState(root)
	remote := "origin"
	if strings.Contains(upstream, "/") {
		remote = strings.SplitN(upstream, "/", 2)[0]
	}
	if _, err := gitOutput(root, "fetch", "--quiet", remote); err != nil {
		return upstream, 0, 0
	}
	return upstreamState(root)
}

// rebaseOntoUpstream 把本地提交重放到上游之上；失败时中止变基，不让仓库停在中间态。
func rebaseOntoUpstream(root string) error {
	if _, err := gitOutput(root, "rebase", "--quiet", "--autostash", "@{u}"); err != nil {
		if rebaseInProgress(root) {
			_, _ = gitOutput(root, "rebase", "--abort")
			return fmt.Errorf("自动变基到上游有冲突，已中止变基（本地提交仍在），"+
				"请手动 git pull --rebase 解决后重试: %w", err)
		}
		return err
	}
	return nil
}

// rebaseInProgress 判断仓库是否停在未完成的变基过程中。
func rebaseInProgress(root string) bool {
	out, err := gitOutput(root, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return false
	}
	gitDir := strings.TrimSpace(out)
	for _, m := range []string{"rebase-merge", "rebase-apply"} {
		if _, err := os.Stat(filepath.Join(gitDir, m)); err == nil {
			return true
		}
	}
	return false
}

// gitOutput 在指定仓库里跑 git，返回 stdout；失败时带上 stderr。
func gitOutput(root string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", root}, args...)...)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return string(out), fmt.Errorf("%s", msg)
	}
	return string(out), nil
}

// unpin 从 lock 里移除某个技能，返回是否真的移除。
func (a *app) unpin(name string) bool {
	kept := a.lock.Skills[:0]
	removed := false
	for _, e := range a.lock.Skills {
		if e.Name == name {
			removed = true
			continue
		}
		kept = append(kept, e)
	}
	if removed {
		a.lock.Skills = kept
	}
	return removed
}
