GO ?= go
# The bridge is pure Go, so build and test with cgo disabled. This matches the
# container image (deploy/compose/Dockerfile.bridge) and avoids the Go 1.21.x
# macOS failure where cgo-linked binaries lack LC_UUID and dyld aborts them.
# Override on the command line if a cgo build is ever needed: make CGO_ENABLED=1
export CGO_ENABLED := 0
BRIDGE_DIR := bridge
MOD_DIR := mod/kubetorio
REVIEW_DIR := .github/advisory-reviewer
DIST_DIR := dist
MOD_NAME := kubetorio
MOD_VERSION := $(shell awk -F'"' '/"version"[[:space:]]*:/ {print $$4; exit}' $(MOD_DIR)/info.json)
MOD_ZIP := $(DIST_DIR)/$(MOD_NAME)_$(MOD_VERSION).zip
COMPOSE_FILE := deploy/compose/compose.yaml
FACTORIO_IMAGE ?= kubetorio-factorio:dev
RCON_PASSWORD ?= kubetorio
GAME_PASSWORD ?= kubetorio
KIND_CLUSTER ?= kubetorio
BASE ?= main

.PHONY: build test lint fmt mod-zip image dev e2e protocol-docs review visual-guide

build:
	cd $(BRIDGE_DIR) && $(GO) build -o bin/kubetorio ./cmd/kubetorio

test:
	cd $(BRIDGE_DIR) && $(GO) test ./...

lint:
	@cd $(BRIDGE_DIR) && files="$$(gofmt -l .)" && if [ -n "$$files" ]; then printf 'gofmt needed:\n%s\n' "$$files"; exit 1; fi
	cd $(BRIDGE_DIR) && $(GO) vet ./...

fmt:
	cd $(BRIDGE_DIR) && gofmt -w .

protocol-docs:
	cd $(BRIDGE_DIR) && $(GO) generate ./internal/protocol

visual-guide:
	@command -v python3 >/dev/null 2>&1 || { echo "python3 is required for make visual-guide"; exit 1; }
	@python3 -c 'from PIL import Image; Image.Resampling' 2>/dev/null || { echo "Pillow >= 9.1 is required: python3 -m pip install Pillow"; exit 1; }
	python3 docs/visual-vocabulary/build.py

review:
	@command -v git >/dev/null 2>&1 || { echo "git is required for make review"; exit 1; }
	@command -v node >/dev/null 2>&1 || { echo "node >= 22.19.0 is required for make review"; exit 1; }
	@node $(REVIEW_DIR)/local-review.mjs --base "$(BASE)"

mod-zip:
	@mkdir -p $(DIST_DIR)
	rm -f $(MOD_ZIP)
	cd mod && zip -qr ../$(MOD_ZIP) $(MOD_NAME) -x '*.DS_Store'
	@echo "$(MOD_ZIP)"

image:
	docker build --platform linux/amd64 -t $(FACTORIO_IMAGE) -f deploy/compose/Dockerfile.factorio .

e2e: build mod-zip image
	cd $(BRIDGE_DIR) && KUBETORIO_FACTORIO_IMAGE="$(FACTORIO_IMAGE)" \
		KUBETORIO_MOD_ZIP="../$(MOD_ZIP)" \
		$(GO) test ./internal/headless -run 'TestHeadless' -count=1 -v

dev: mod-zip
	@command -v docker >/dev/null 2>&1 || { echo "docker is required for make dev"; exit 1; }
	@command -v kind >/dev/null 2>&1 || { echo "kind is required for make dev"; exit 1; }
	@command -v kubectl >/dev/null 2>&1 || { echo "kubectl is required for make dev"; exit 1; }
	@kind get clusters 2>/dev/null | grep -qx "$(KIND_CLUSTER)" || kind create cluster --name "$(KIND_CLUSTER)"
	kubectl --context "kind-$(KIND_CLUSTER)" apply -f test/fixtures/demo
	KUBETORIO_MOD_VERSION="$(MOD_VERSION)" KUBETORIO_RCON_PASSWORD="$(RCON_PASSWORD)" \
		GAME_PASSWORD="$(GAME_PASSWORD)" \
		docker compose -f $(COMPOSE_FILE) up --build -d
	@printf '\nKubetorio dev stack is starting.\n'
	@printf '  Factorio: 127.0.0.1:34197 (game password: %s)\n' "$(GAME_PASSWORD)"
	@printf '  RCON:     127.0.0.1:27015 (loopback only, password: %s)\n' "$(RCON_PASSWORD)"
	@printf '  Logs:     docker compose -f %s logs -f\n' "$(COMPOSE_FILE)"
