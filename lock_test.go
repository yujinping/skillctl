package main

import (
	"strings"
	"testing"
)

func TestLockSourceValidation(t *testing.T) {
	base := Entry{
		Name:     "demo",
		Repo:     "https://example.com/demo.git",
		Ref:      "main",
		Commit:   strings.Repeat("a", 40),
		Path:     "skills/demo",
		TreeHash: "hash",
	}
	l := &Lock{Version: 2, Skills: []Entry{base}}
	if err := l.validate(); err != nil {
		t.Fatalf("vendor 条目应通过: %v", err)
	}
	if l.Skills[0].remote() || l.Skills[0].builtin() || !l.Skills[0].vendor() {
		t.Fatal("空 source 应为 vendor")
	}

	l.Skills[0].Source = "registry"
	if err := l.validate(); err != nil {
		t.Fatalf("registry 条目应通过: %v", err)
	}
	if !l.Skills[0].remote() {
		t.Fatal("registry remote() 应为 true")
	}

	l.Skills[0] = Entry{Name: "builtin", Source: "builtin", Path: "skills/builtin", TreeHash: "hash"}
	if err := l.validate(); err != nil {
		t.Fatalf("builtin 条目应通过: %v", err)
	}
	if !l.Skills[0].builtin() {
		t.Fatal("builtin builtin() 应为 true")
	}

	l.Skills[0].Repo = "https://example.com/x.git"
	if err := l.validate(); err == nil {
		t.Fatal("builtin 带 repo 应被拒绝")
	}

	l.Skills[0] = Entry{Name: "bad", Source: "remote", Path: "skills/bad", TreeHash: "hash"}
	if err := l.validate(); err == nil {
		t.Fatal("未知 source 应被拒绝")
	}
}

func TestLockRemove(t *testing.T) {
	l := &Lock{Skills: []Entry{{Name: "a"}, {Name: "b"}}}
	if !l.remove("a") {
		t.Fatal("应移除 a")
	}
	if len(l.Skills) != 1 || l.Skills[0].Name != "b" {
		t.Fatalf("移除结果不对: %+v", l.Skills)
	}
	if l.remove("missing") {
		t.Fatal("不存在的条目不应报告移除")
	}
}
