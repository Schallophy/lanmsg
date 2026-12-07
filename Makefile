# lanmsg — 局域网消息工具

GO ?= go
BIN_DIR := bin
APP := lanmsg
NODE := lanmsg-node

.PHONY: all build build-mac build-win build-linux build-purego node test test-race test-frontend vet fmt clean run install-dev

all: build

## build: 构建当前平台的二进制
build:
	@mkdir -p $(BIN_DIR)
	$(GO) build -trimpath -o $(BIN_DIR)/$(APP) ./cmd/$(APP)
	@echo "built $(BIN_DIR)/$(APP)"

## build-mac: 构建 macOS 二进制
build-mac: build

## build-win: 从 macOS 交叉编译 Windows 二进制
build-win:
	@mkdir -p $(BIN_DIR)
	CGO_ENABLED=0 GOOS=windows GOARCH=amd64 $(GO) build -tags purego -trimpath \
		-ldflags "-s -w -H windowsgui" -o $(BIN_DIR)/$(APP).exe ./cmd/$(APP)
	@echo "built $(BIN_DIR)/$(APP).exe"

## build-linux: 从 macOS 交叉编译 Linux 二进制
build-linux:
	@mkdir -p $(BIN_DIR)
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 $(GO) build -tags purego -trimpath \
		-ldflags "-s -w" -o $(BIN_DIR)/$(APP)-linux ./cmd/$(APP)
	@echo "built $(BIN_DIR)/$(APP)-linux"

## build-purego: 构建不使用 cgo 的 macOS 二进制
build-purego:
	@mkdir -p $(BIN_DIR)
	CGO_ENABLED=0 $(GO) build -trimpath -tags purego -o $(BIN_DIR)/$(APP)-purego ./cmd/$(APP)
	@echo "built $(BIN_DIR)/$(APP)-purego"

## node: 构建无界面节点（用于测试）
node:
	@mkdir -p $(BIN_DIR)
	$(GO) build -trimpath -o $(BIN_DIR)/$(NODE) ./cmd/$(NODE)

## test: 运行测试
test:
	$(GO) test ./...
	@node frontend/tests/main.test.mjs
	@node frontend/tests/theme.test.mjs

## test-race: 用竞态检测器跑测试
test-race:
	$(GO) test -race ./...

## test-frontend: 只跑前端测试
test-frontend:
	@node frontend/tests/main.test.mjs
	@node frontend/tests/theme.test.mjs

## vet: 静态检查
vet:
	$(GO) vet ./...

## fmt: 格式化
fmt:
	$(GO) fmt ./...

## run: 运行开发版本
run:
	$(GO) run ./cmd/$(APP)

## clean: 清理产物
clean:
	rm -rf $(BIN_DIR)
