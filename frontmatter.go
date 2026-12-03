package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// validateSkillDir 校验技能目录的 SKILL.md frontmatter。
func validateSkillDir(dir, name string) error {
	md := filepath.Join(dir, "SKILL.md")
	if !isFile(md) {
		return fmt.Errorf("缺少 SKILL.md")
	}
	fields, err := readFrontmatter(md)
	if err != nil {
		return fmt.Errorf("SKILL.md frontmatter 解析失败: %w", err)
	}
	gotName := strings.TrimSpace(fields["name"])
	if gotName == "" {
		return fmt.Errorf("frontmatter 缺少 name")
	}
	if gotName != name {
		return fmt.Errorf("frontmatter name %q 与 %q 不一致", gotName, name)
	}
	desc := strings.TrimSpace(fields["description"])
	if desc == "" {
		return fmt.Errorf("frontmatter 缺少 description")
	}
	if n := len([]rune(desc)); n > 1024 {
		return fmt.Errorf("description 长度 %d 超过 1024", n)
	}
	return nil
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
