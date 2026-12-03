package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
)

// installManifest 记录“上次 sync 装了哪些技能”，用于安全清理：
// 只删除自己装过、且已不在 lock 里的目录，不碰用户手工放的技能。
const manifestFileName = ".skills-manifest.json"

type installManifest struct {
	Version   int      `json:"version"`
	Skills    []string `json:"skills"`
	UpdatedAt string   `json:"updated_at,omitempty"`
}

func manifestPath(installDir string) string {
	return filepath.Join(installDir, manifestFileName)
}

// readManifest 读取本地安装记录；ok=false 表示没有记录（首次运行或旧安装目录）。
func readManifest(installDir string) (set map[string]bool, ok bool, err error) {
	b, rerr := os.ReadFile(manifestPath(installDir))
	if rerr != nil {
		if os.IsNotExist(rerr) {
			return nil, false, nil
		}
		return nil, false, rerr
	}
	var m installManifest
	if uerr := json.Unmarshal(b, &m); uerr != nil {
		return nil, false, fmt.Errorf("%s 解析失败: %w", manifestPath(installDir), uerr)
	}
	set = make(map[string]bool, len(m.Skills))
	for _, n := range m.Skills {
		set[n] = true
	}
	return set, true, nil
}

// writeManifest 以临时文件 + rename 的方式原子更新安装记录。
func writeManifest(installDir string, names []string) error {
	sorted := append([]string(nil), names...)
	sort.Strings(sorted)
	b, err := json.MarshalIndent(installManifest{
		Version:   1,
		Skills:    sorted,
		UpdatedAt: nowUTC(),
	}, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	path := manifestPath(installDir)
	tmp := path + ".tmp"
	if werr := os.WriteFile(tmp, b, 0o644); werr != nil {
		return werr
	}
	if rerr := os.Rename(tmp, path); rerr != nil {
		_ = os.Remove(tmp)
		return rerr
	}
	return nil
}
