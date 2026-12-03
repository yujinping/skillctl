package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestEntrySourceKinds(t *testing.T) {
	if !(Entry{Source: "registry"}).remote() {
		t.Fatal("registry 应为 remote")
	}
	if !(Entry{Source: "builtin"}).builtin() {
		t.Fatal("builtin 应为 builtin")
	}
	if !(Entry{}).vendor() {
		t.Fatal("空 source 应为 vendor")
	}
	if !(Entry{Source: "vendor"}).vendor() {
		t.Fatal("vendor 应为 vendor")
	}
}

func TestEnsureRealInstallDirRemovesSymlink(t *testing.T) {
	root := t.TempDir()
	real := filepath.Join(root, "real")
	if err := os.MkdirAll(real, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	converted, err := ensureRealInstallDir(link)
	if err != nil {
		t.Fatalf("ensureRealInstallDir: %v", err)
	}
	if !converted {
		t.Fatal("应报告替换了软链")
	}
	fi, err := os.Lstat(link)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		t.Fatal("软链应被删除")
	}
	if !fi.IsDir() {
		t.Fatal("应创建真实目录")
	}
}
