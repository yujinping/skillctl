BIN := bin/skillctl
VERSION ?= 0.1.2
LDFLAGS := -s -w -X main.version=$(VERSION)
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

install: build
	install -m 0755 $(BIN) "$$(go env GOPATH)/bin/skillctl"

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