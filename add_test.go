package main

import "testing"

func TestAddSourceDefault(t *testing.T) {
	if !addRemote(false, false) {
		t.Fatal("add --repo 默认应为远程")
	}
	if addRemote(true, false) {
		t.Fatal("--vendor 应为仓库副本")
	}
	if addRemote(false, true) {
		t.Fatal("--existing 应隐含 vendor")
	}
}
