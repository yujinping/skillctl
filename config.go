package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/BurntSushi/toml"
)

// configRelPath 是技能仓库内约定的配置文件位置。
const configRelPath = "config/skills/config.toml"

// config 是仓库配置或用户配置的公共结构。
type config struct {
	Install  installConfig  `toml:"install"`
	Registry registryConfig `toml:"registry"`
	Remote   remoteConfig   `toml:"remote"`
}

type installConfig struct {
	// Dir 是技能安装根目录，支持 ~ 前缀。
	Dir string `toml:"dir"`
}

type registryConfig struct {
	// Index 是技能集合站索引地址：http(s)://、file:// 或本地路径；为空表示不使用。
	Index string `toml:"index"`
}

type remoteConfig struct {
	// Repo 是技能仓库的 git 地址；消费端 sync 用它拉 lock 和 builtin 技能。
	Repo string `toml:"repo"`
	// Ref 是远端分支 / tag / commit，默认 main。
	Ref string `toml:"ref"`
}

func defaultConfig() config {
	return config{
		Install: installConfig{Dir: "~/.agents/skills"},
		Remote:  remoteConfig{Ref: "main"},
	}
}

// loadConfig 读取 <root>/config/skills/config.toml；文件不存在时返回默认配置。
func loadConfig(root, path string) (config, string, error) {
	if path == "" {
		path = filepath.Join(root, configRelPath)
		// 兼容旧路径：新目录不存在时回退到 config/skillctl/config.toml。
		if _, err := os.Stat(path); os.IsNotExist(err) {
			old := filepath.Join(root, "config/skillctl/config.toml")
			if _, err := os.Stat(old); err == nil {
				path = old
			}
		}
	}
	return loadConfigAt(path)
}

// loadUserConfig 读取消费端配置：--config / SKILLS_CONFIG / ~/.config/skills/config.toml。
func loadUserConfig(path string) (config, string, error) {
	if path == "" {
		path = defaultUserConfigPath()
	}
	return loadConfigAt(path)
}

func defaultUserConfigPath() string {
	if env := strings.TrimSpace(os.Getenv("SKILLS_CONFIG")); env != "" {
		return expandHome(env)
	}
	return expandHome("~/.config/skills/config.toml")
}

func loadConfigAt(path string) (config, string, error) {
	path = expandHome(path)
	cfg := defaultConfig()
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
	c.Registry.Index = strings.TrimSpace(c.Registry.Index)
	c.Remote.Repo = strings.TrimSpace(c.Remote.Repo)
	c.Remote.Ref = strings.TrimSpace(c.Remote.Ref)
	if c.Remote.Repo != "" && c.Remote.Ref == "" {
		c.Remote.Ref = "main"
	}
}

func (c *config) validate() error {
	if c.Registry.Index != "" {
		u := c.Registry.Index
		if strings.Contains(u, "://") &&
			!strings.HasPrefix(u, "http://") &&
			!strings.HasPrefix(u, "https://") &&
			!strings.HasPrefix(u, "file://") {
			return fmt.Errorf("registry.index 只支持 http(s)://、file:// 或本地路径，实际 %q", u)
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

// registryIndex 返回集合站索引地址；为空表示未配置。
func (c config) registryIndex() string {
	return strings.TrimSpace(c.Registry.Index)
}

func (c config) remoteRepo() string {
	return strings.TrimSpace(c.Remote.Repo)
}

func (c config) remoteRef() string {
	if c.Remote.Ref == "" {
		return "main"
	}
	return c.Remote.Ref
}
