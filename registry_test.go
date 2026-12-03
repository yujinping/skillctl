package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeIndex(t *testing.T, body string) string {
	t.Helper()
	dir := t.TempDir()
	src := filepath.Join(dir, "skills.json")
	if err := os.WriteFile(src, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return "file://" + src
}

func TestLoadRegistryIndexDefaultsAndLookup(t *testing.T) {
	src := writeIndex(t, `{"version":1,"skills":[{"name":"handoff","repo":"https://example.com/handoff.git"}]}`)
	idx, err := loadRegistryIndex(src, t.TempDir())
	if err != nil {
		t.Fatalf("loadRegistryIndex: %v", err)
	}
	s, ok := idx.find("handoff")
	if !ok {
		t.Fatal("handoff 未找到")
	}
	if s.Ref != "main" {
		t.Fatalf("ref 默认值 = %q，想要 main", s.Ref)
	}
	if s.Path != "skills/handoff" {
		t.Fatalf("path 默认值 = %q，想要 skills/handoff", s.Path)
	}
	if _, ok := idx.find("missing"); ok {
		t.Fatal("不存在的技能被找到")
	}
}

func TestRegistryIndexRejectsDuplicateAndBadPath(t *testing.T) {
	cases := []string{
		`{"skills":[{"name":"a","repo":"r"},{"name":"a","repo":"r2"}]}`,
		`{"skills":[{"name":"a","repo":"r","path":"../escape"}]}`,
		`{"skills":[{"name":"a","repo":"r","path":"/abs"}]}`,
		`{"skills":[{"name":"Bad_Name","repo":"r"}]}`,
		`{"skills":[{"name":"a"}]}`,
	}
	for _, body := range cases {
		src := writeIndex(t, body)
		if _, err := loadRegistryIndex(src, t.TempDir()); err == nil {
			t.Fatalf("期望报错，实际通过: %s", body)
		}
	}
}

func TestReadRegistrySourceLocalPathRelativeToRoot(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "idx.json"), []byte(`{"skills":[]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := loadRegistryIndex("idx.json", root); err != nil {
		t.Fatalf("相对路径应按 root 解析: %v", err)
	}
}

func TestRegistryIndexEmptySource(t *testing.T) {
	_, err := loadRegistryIndex("  ", t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "未配置") {
		t.Fatalf("空地址应提示未配置，实际 %v", err)
	}
}
