BIN := bin/skillctl
# 版本号以 git tag 为准（v0.1.2 -> 0.1.2），也可 make VERSION=0.1.3 覆盖。
# 没有 tag（浅克隆、源码包、CI 未 fetch tags）时退到 0.0.1，绝不把 commit 推号当版本号。
# 注意：main.go 里的默认值要跟 tag 一起改，go install 不经 ldflags，用的就是它。
VERSION ?= $(or $(shell git describe --tags --abbrev=0 2>/dev/null | sed 's/^v//'),0.0.1)
LDFLAGS := -s -w -X main.version=$(VERSION)
BIN_DIR ?= $(HOME)/.local/bin
PLATFORMS := darwin/amd64 darwin/arm64 linux/amd64 linux/arm64 windows/amd64

.PHONY: build e2e vet fmt check install release clean

build:
	go build -trimpath -ldflags '$(LDFLAGS)' -o $(BIN) .

e2e: build
	BIN=$(CURDIR)/$(BIN) ./e2e.sh

vet:
	go vet ./...

check: vet e2e

fmt:
	gofmt -w .

# 与 install.sh 保持一致，默认装到 ~/.local/bin，避免和 GOPATH/bin 里的旧副本互相遮蔽。
install: build
	install -m 0755 $(BIN) "$(BIN_DIR)/skillctl"
	@"$(BIN_DIR)/skillctl" --version

release:
	@mkdir -p dist
	@for p in $(PLATFORMS); do \
		os=$${p%/*}; arch=$${p#*/}; ext=""; \
		if [ "$$os" = windows ]; then ext=.exe; fi; \
		echo "构建 dist/skillctl-$$os-$$arch$$ext"; \
		GOOS=$$os GOARCH=$$arch CGO_ENABLED=0 go build -trimpath \
			-ldflags '$(LDFLAGS)' -o dist/skillctl-$$os-$$arch$$ext . || exit 1; \
	done

clean:
	rm -rf bin dist .gocache .gomodcache .gotmp