package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type verifyResult struct {
	Name     string   `json:"name"`
	OK       bool     `json:"ok"`
	Errors   []string `json:"errors,omitempty"`
	Warnings []string `json:"warnings,omitempty"`
}

func cmdVerify(args []string) int {
	fs := flag.NewFlagSet("verify", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	root, jsonOut := commonFlags(fs)
	if !parseOrFail(fs, args) {
		return 2
	}
	a, err := newApp(*root)
	if err != nil {
		return fail(err)
	}
	defer a.close()

	idxs, unknown := a.selectEntries(fs.Args())
	results := make([]verifyResult, 0, len(idxs))
	for _, i := range idxs {
		results = append(results, a.verifyOne(i))
	}

	if *jsonOut {
		printJSON(struct {
			Root    string         `json:"root"`
			Skills  []verifyResult `json:"skills"`
			Unknown []string       `json:"unknown,omitempty"`
		}{a.root, results, unknown})
	} else if len(results) == 0 && len(unknown) == 0 {
		fmt.Println("lock 中没有登记任何技能")
	} else {
		for _, r := range results {
			status := "ok"
			if !r.OK {
				status = "FAIL"
			}
			fmt.Printf("%s\t%s\n", r.Name, status)
			for _, e := range r.Errors {
				fmt.Printf("  错误: %s\n", e)
			}
			for _, w := range r.Warnings {
				fmt.Printf("  警告: %s\n", w)
			}
		}
		bad := 0
		for _, r := range results {
			if !r.OK {
				bad++
			}
		}
		fmt.Printf("\n共 %d 个技能: %d 通过, %d 失败\n", len(results), len(results)-bad, bad)
	}
	for _, n := range unknown {
		fmt.Fprintf(os.Stderr, "%s: 未在 lock 中\n", n)
	}
	if len(unknown) > 0 || hasVerifyErrors(results) {
		return 2
	}
	return 0
}

func (a *app) verifyOne(i int) verifyResult {
	e := a.lock.Skills[i]
	r := verifyResult{Name: e.Name, OK: true}
	dest := a.dest(e.Name)

	skillMD := filepath.Join(dest, "SKILL.md")
	if !isDir(dest) {
		r.Errors = append(r.Errors, "目录不存在: "+dest)
		r.OK = false
		return r
	}
	if !isFile(skillMD) {
		r.Errors = append(r.Errors, "缺少 SKILL.md")
		r.OK = false
		return r
	}

	fields, err := readFrontmatter(skillMD)
	if err != nil {
		r.Errors = append(r.Errors, "SKILL.md frontmatter 解析失败: "+err.Error())
		r.OK = false
	} else {
		name := strings.TrimSpace(fields["name"])
		desc := strings.TrimSpace(fields["description"])
		if name == "" {
			r.Errors = append(r.Errors, "frontmatter 缺少 name")
			r.OK = false
		} else if name != e.Name {
			r.Errors = append(r.Errors, fmt.Sprintf("frontmatter name %q 与 lock 中的 %q 不一致", name, e.Name))
			r.OK = false
		}
		if desc == "" {
			r.Errors = append(r.Errors, "frontmatter 缺少 description")
			r.OK = false
		} else if n := len([]rune(desc)); n > 1024 {
			r.Errors = append(r.Errors, fmt.Sprintf("description 长度 %d 超过 1024", n))
			r.OK = false
		}
	}

	if ts, herr := hashTree(dest); herr != nil {
		r.Warnings = append(r.Warnings, "计算目录哈希失败: "+herr.Error())
	} else if ts.Hash != e.TreeHash {
		r.Warnings = append(r.Warnings, "工作区与 pinned 上游不一致（本地有改动）")
	}

	if w := checkInstallLink(a.root, e.Name, dest); w != "" {
		r.Warnings = append(r.Warnings, w)
	}
	return r
}

func checkInstallLink(root, name, dest string) string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	skillsDir := filepath.Join(home, ".agents", "skills")
	if !isDir(skillsDir) {
		return ""
	}
	// 整个 skills 目录被软链到本仓库时，不再要求单个技能软链。
	if fi, lerr := os.Lstat(skillsDir); lerr == nil && fi.Mode()&os.ModeSymlink != 0 {
		got, gerr := filepath.EvalSymlinks(skillsDir)
		want, werr := filepath.EvalSymlinks(filepath.Join(root, "skills"))
		if gerr == nil && werr == nil {
			if got == want {
				return ""
			}
			return fmt.Sprintf("~/.agents/skills 指向 %s，不是本仓库 skills/", got)
		}
	}
	link := filepath.Join(skillsDir, name)
	fi, err := os.Lstat(link)
	if err != nil {
		if os.IsNotExist(err) {
			return "未安装到 ~/.agents/skills/" + name
		}
		return "检查 ~/.agents 软链失败: " + err.Error()
	}
	if fi.Mode()&os.ModeSymlink == 0 {
		return "~/.agents/skills/" + name + " 不是软链"
	}
	got, err := filepath.EvalSymlinks(link)
	if err != nil {
		return "~/.agents 软链无法解析: " + err.Error()
	}
	want, err := filepath.EvalSymlinks(dest)
	if err != nil {
		want = dest
	}
	if got != want {
		return fmt.Sprintf("~/.agents/skills/%s 指向 %s，不是工作区目录", name, got)
	}
	return ""
}

func hasVerifyErrors(results []verifyResult) bool {
	for _, r := range results {
		if !r.OK {
			return true
		}
	}
	return false
}

// readFrontmatter 解析 SKILL.md 顶部 --- 之间的简单 YAML 字段。
func readFrontmatter(path string) (map[string]string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	text := strings.ReplaceAll(string(b), "\r\n", "\n")
	lines := strings.Split(text, "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != "---" {
		return nil, fmt.Errorf("文件未以 --- 开头")
	}
	fields := map[string]string{}
	key := ""
	var block []string
	flush := func() {
		if key != "" {
			fields[key] = strings.TrimSpace(strings.Join(block, "\n"))
		}
		key, block = "", nil
	}
	for i := 1; i < len(lines); i++ {
		line := lines[i]
		if strings.TrimSpace(line) == "---" {
			flush()
			return fields, nil
		}
		if key != "" && (strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t")) {
			block = append(block, strings.TrimSpace(line))
			continue
		}
		flush()
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		if k == "" {
			continue
		}
		v = strings.TrimSpace(v)
		switch v {
		case "|", ">", "|-", ">-", "|+", ">+":
			key = k
		default:
			fields[k] = unquoteYAML(v)
		}
	}
	return nil, fmt.Errorf("frontmatter 未闭合（缺少结尾 ---）")
}

func unquoteYAML(v string) string {
	if len(v) >= 2 {
		if (v[0] == '"' && v[len(v)-1] == '"') || (v[0] == '\'' && v[len(v)-1] == '\'') {
			return v[1 : len(v)-1]
		}
	}
	return v
}
