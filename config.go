package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/BurntSushi/toml"
)

// configRelPath 是仓库内约定的配置文件位置。
const configRelPath = "config/skillctl/config.toml"

// config 描述 sync 的目标形态：git 技能装到哪、官方技能是否交给 dws。
type config struct {
	Install installConfig `toml:"install"`
	DWS     dwsConfig     `toml:"dws"`
}

type installConfig struct {
	// Dir 是技能安装根目录，支持 ~ 前缀。
	Dir string `toml:"dir"`
	// LinkAll 为 true 时链接 skills/ 下所有含 SKILL.md 的目录，
	// 否则只链接 lock 中登记的技能。
	LinkAll bool `toml:"link_all"`
}

type dwsConfig struct {
	// Enabled 为 true 时，由 dws 安装官方技能，仓库不再维护这些副本。
	Enabled bool   `toml:"enabled"`
	Bin     string `toml:"bin"`
	// Mode 对应 dws skill setup --mode（mono | multi）。
	Mode string `toml:"mode"`
	// Target 对应 dws skill setup --target。
	Target string `toml:"target"`
	// MinVersion 是要求的 dws 最低版本，低于则 sync 直接报错。
	MinVersion string `toml:"min_version"`
	// Skills 是交给 dws 管理的技能名；为空表示 dws 全量安装。
	Skills []string `toml:"skills"`
}

func defaultConfig() config {
	return config{
		Install: installConfig{
			Dir:     "~/.agents/skills",
			LinkAll: true,
		},
		DWS: dwsConfig{
			Bin:    "dws",
			Mode:   "multi",
			Target: "agents",
		},
	}
}

// loadConfig 读取 <root>/config/skillctl/config.toml；文件不存在时返回默认配置。
func loadConfig(root, path string) (config, string, error) {
	cfg := defaultConfig()
	if path == "" {
		path = filepath.Join(root, configRelPath)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return cfg, path, nil
		}
		return cfg, path, fmt.Errorf("读取配置 %s 失败: %w", path, err)
	}
	if _, err := toml.Decode(string(b), &cfg); err != nil {
		return cfg, path, fmt.Errorf("解析配置 %s 失败: %w", path, err)
	}
	cfg.normalize()
	if err := cfg.validate(); err != nil {
		return cfg, path, fmt.Errorf("%s: %w", path, err)
	}
	return cfg, path, nil
}

func (c *config) normalize() {
	c.Install.Dir = strings.TrimSpace(c.Install.Dir)
	if c.Install.Dir == "" {
		c.Install.Dir = "~/.agents/skills"
	}
	c.DWS.Bin = strings.TrimSpace(c.DWS.Bin)
	if c.DWS.Bin == "" {
		c.DWS.Bin = "dws"
	}
	c.DWS.Mode = strings.TrimSpace(c.DWS.Mode)
	if c.DWS.Mode == "" {
		c.DWS.Mode = "multi"
	}
	c.DWS.Target = strings.TrimSpace(c.DWS.Target)
	if c.DWS.Target == "" {
		c.DWS.Target = "agents"
	}
}

func (c *config) validate() error {
	switch c.DWS.Mode {
	case "mono", "multi":
	default:
		return fmt.Errorf("dws.mode 只能是 mono 或 multi，实际 %q", c.DWS.Mode)
	}
	if c.DWS.Target == "" {
		return fmt.Errorf("dws.target 不能为空")
	}
	if c.DWS.Enabled && len(c.DWS.Skills) == 0 {
		return fmt.Errorf("dws.enabled 为 true 时必须显式列出 dws.skills，避免误覆盖仓库里的自建技能")
	}
	for _, n := range c.DWS.Skills {
		if !nameRe.MatchString(n) {
			return fmt.Errorf("dws.skills 中的技能名 %q 不合法", n)
		}
	}
	return nil
}

// expandHome 展开 ~ 前缀；不改变其他路径。
func expandHome(path string) string {
	if path == "~" {
		if home, err := os.UserHomeDir(); err == nil {
			return home
		}
		return path
	}
	if strings.HasPrefix(path, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, path[2:])
		}
	}
	return path
}

func (c config) installDir() string {
	return expandHome(c.Install.Dir)
}

// dwsManaged 判断某个技能是否交给 dws 管理。
func (c config) dwsManaged(name string) bool {
	if !c.DWS.Enabled {
		return false
	}
	if len(c.DWS.Skills) == 0 {
		return false
	}
	for _, n := range c.DWS.Skills {
		if n == name {
			return true
		}
	}
	return false
}
