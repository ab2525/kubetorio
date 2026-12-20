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
# Live e2e harness pins. Keep the node image in sync with test/e2e/harness_test.go
# and docs/DECISIONS.md.
KIND_NODE_IMAGE ?= kindest/node:v1.31.0
E2E_BRIDGE_BIN := $(DIST_DIR)/kubetorio-linux-amd64
E2E_RUN ?= TestLiveReadOnly

.PHONY: build test lint fmt mod-zip image dev e2e e2e-live protocol-docs review visual-guide

build:
	cd $(BRIDGE_DIR) && $(GO) build -o bin/kubetorio ./cmd/kubetorio

test:
	cd $(BRIDGE_DIR) && $(GO) test ./...

lint:
	@cd $(BRIDGE_DIR) && files="$$(gofmt -l .)" && if [ -n "$$files" ]; then printf 'gofmt needed:\n%s\n' "$$files"; exit 1; fi
	cd $(BRIDGE_DIR) && $(GO) vet ./...
	@cd test/e2e && files="$$(gofmt -l .)" && if [ -n "$$files" ]; then printf 'gofmt needed:\n%s\n' "$$files"; exit 1; fi
	cd test/e2e && $(GO) vet ./...

fmt:
	cd $(BRIDGE_DIR) && gofmt -w .
	cd test/e2e && gofmt -w .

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

# Live M2 scenarios: kind + headless Factorio + bridge. The harness creates
# the kind cluster, starts test/e2e/compose.yaml, and runs the scenario tests.
e2e-live: mod-zip image
	@command -v kind >/dev/null 2>&1 || { echo "kind is required for make e2e-live"; exit 1; }
	@command -v kubectl >/dev/null 2>&1 || { echo "kubectl is required for make e2e-live"; exit 1; }
	cd $(BRIDGE_DIR) && GOOS=linux GOARCH=amd64 $(GO) build -o ../$(E2E_BRIDGE_BIN) ./cmd/kubetorio
	cd test/e2e && KUBETORIO_E2E=1 \
		KUBETORIO_FACTORIO_IMAGE="$(FACTORIO_IMAGE)" \
		KUBETORIO_MOD_ZIP="$(abspath $(MOD_ZIP))" \
		KUBETORIO_E2E_BRIDGE_BINARY="$(abspath $(E2E_BRIDGE_BIN))" \
		KUBETORIO_KIND_NODE_IMAGE="$(KIND_NODE_IMAGE)" \
		$(GO) test -count=1 -v -timeout 25m -run '$(E2E_RUN)' ./...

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
