GO ?= go
BRIDGE_DIR := bridge

.PHONY: build test lint fmt

build:
	cd $(BRIDGE_DIR) && $(GO) build -o bin/kubetorio ./cmd/kubetorio

test:
	cd $(BRIDGE_DIR) && $(GO) test ./...

lint:
	@cd $(BRIDGE_DIR) && files="$$(gofmt -l .)" && if [ -n "$$files" ]; then printf 'gofmt needed:\n%s\n' "$$files"; exit 1; fi
	cd $(BRIDGE_DIR) && $(GO) vet ./...

fmt:
	cd $(BRIDGE_DIR) && gofmt -w .
