package main

import "testing"

func TestConfigRegistryIndexNormalize(t *testing.T) {
	c := defaultConfig()
	c.Registry.Index = "  https://example.com/skills.json  "
	c.normalize()
	if c.Registry.Index != "https://example.com/skills.json" {
		t.Fatalf("index 未 trim: %q", c.Registry.Index)
	}
	if err := c.validate(); err != nil {
		t.Fatalf("合法 index 被拒绝: %v", err)
	}
}

func TestConfigRegistryIndexScheme(t *testing.T) {
	c := defaultConfig()
	c.Registry.Index = "ftp://example.com/skills.json"
	if err := c.validate(); err == nil {
		t.Fatal("ftp:// 应被拒绝")
	}
	c.Registry.Index = "file:///tmp/skills.json"
	if err := c.validate(); err != nil {
		t.Fatalf("file:// 应被允许: %v", err)
	}
}

func TestConfigRemoteRefDefault(t *testing.T) {
	c := defaultConfig()
	c.Remote.Repo = "https://example.com/skills.git"
	c.Remote.Ref = ""
	c.normalize()
	if c.remoteRef() != "main" {
		t.Fatalf("remote ref 默认值 = %q", c.remoteRef())
	}
	if c.remoteRepo() != "https://example.com/skills.git" {
		t.Fatalf("remote repo = %q", c.remoteRepo())
	}
}

func TestDefaultUserConfigPath(t *testing.T) {
	t.Setenv("SKILLS_CONFIG", "~/custom-skills.toml")
	got := defaultUserConfigPath()
	if got == "" || got == "~/custom-skills.toml" {
		t.Fatalf("SKILLS_CONFIG 未展开: %q", got)
	}
}
