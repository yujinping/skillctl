package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

// registryMaxBytes 限制索引体积，避免误配大文件把内存撑爆。
const registryMaxBytes = 4 << 20

type registryIndex struct {
	Version int             `json:"version"`
	Skills  []registrySkill `json:"skills"`
}

type registrySkill struct {
	Name        string `json:"name"`
	Repo        string `json:"repo"`
	Ref         string `json:"ref,omitempty"`
	Path        string `json:"path,omitempty"`
	Description string `json:"description,omitempty"`
}

func (s registrySkill) normalized() registrySkill {
	if s.Ref == "" {
		s.Ref = "main"
	}
	if s.Path == "" {
		s.Path = path.Join("skills", s.Name)
	}
	s.Path = path.Clean(s.Path)
	return s
}

// loadRegistryIndex 读取集合站索引；src 支持 http(s)、file:// 和本地路径。
// 本地相对路径按 root 解析，方便把索引和技能仓库放在一起测试。
func loadRegistryIndex(src, root string) (*registryIndex, error) {
	if strings.TrimSpace(src) == "" {
		return nil, fmt.Errorf("未配置技能集合站索引：在 config/skills/config.toml 写 [registry] index，或加 --registry URL")
	}
	b, err := readRegistrySource(src, root)
	if err != nil {
		return nil, err
	}
	var idx registryIndex
	if err := json.Unmarshal(b, &idx); err != nil {
		return nil, fmt.Errorf("解析技能集合站索引 %s 失败: %w", src, err)
	}
	if err := idx.validate(src); err != nil {
		return nil, err
	}
	return &idx, nil
}

func readRegistrySource(src, root string) ([]byte, error) {
	lower := strings.ToLower(src)
	switch {
	case strings.HasPrefix(lower, "http://"), strings.HasPrefix(lower, "https://"):
		client := &http.Client{Timeout: 15 * time.Second}
		req, err := http.NewRequest(http.MethodGet, src, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", "skills/"+version)
		resp, err := client.Do(req)
		if err != nil {
			return nil, fmt.Errorf("拉取技能集合站索引 %s 失败: %w", src, err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("拉取技能集合站索引 %s 失败: HTTP %d", src, resp.StatusCode)
		}
		b, err := io.ReadAll(io.LimitReader(resp.Body, registryMaxBytes+1))
		if err != nil {
			return nil, fmt.Errorf("读取技能集合站索引 %s 失败: %w", src, err)
		}
		if len(b) > registryMaxBytes {
			return nil, fmt.Errorf("技能集合站索引 %s 超过 %d 字节", src, registryMaxBytes)
		}
		return b, nil
	case strings.HasPrefix(lower, "file://"):
		u, err := url.Parse(src)
		if err != nil {
			return nil, fmt.Errorf("解析 %s 失败: %w", src, err)
		}
		return os.ReadFile(u.Path)
	default:
		if !filepath.IsAbs(src) {
			src = filepath.Join(root, src)
		}
		return os.ReadFile(src)
	}
}

func (idx *registryIndex) validate(src string) error {
	seen := map[string]bool{}
	for i := range idx.Skills {
		s := idx.Skills[i].normalized()
		idx.Skills[i] = s
		if !nameRe.MatchString(s.Name) {
			return fmt.Errorf("%s: 第 %d 条技能名 %q 不合法", src, i+1, s.Name)
		}
		if seen[s.Name] {
			return fmt.Errorf("%s: 技能 %q 重复", src, s.Name)
		}
		seen[s.Name] = true
		if strings.TrimSpace(s.Repo) == "" {
			return fmt.Errorf("%s: 技能 %q 缺少 repo", src, s.Name)
		}
		if s.Path == "." || s.Path == ".." || strings.HasPrefix(s.Path, "../") ||
			strings.Contains(s.Path, "/../") || path.IsAbs(s.Path) {
			return fmt.Errorf("%s: 技能 %q 的 path %q 不合法", src, s.Name, s.Path)
		}
	}
	return nil
}

func (idx *registryIndex) find(name string) (registrySkill, bool) {
	for _, s := range idx.Skills {
		if s.Name == name {
			return s, true
		}
	}
	return registrySkill{}, false
}
