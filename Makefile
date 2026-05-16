# ══════════════════════════════════════════════════════════════
#  Trader-DEX-V2 Makefile
#  Usage: make all   — install deps, test everything, build binary
# ══════════════════════════════════════════════════════════════

BINARY_NAME  := trader
BUILD_DIR    := build
GO_MODULE    := github.com/trader-dex-v2
VERSION      := $(shell git describe --tags --always 2>/dev/null || echo "dev")
LDFLAGS      := -w -s -X main.Version=$(VERSION)

.PHONY: all deps deps-go deps-foundry test test-go test-contracts build clean lint fmt help docker

# ── Default: full pipeline ──
all: deps lint test build
	@echo ""
	@echo "══════════════════════════════════════════════════════"
	@echo "  ✅  All done! Binary: $(BUILD_DIR)/$(BINARY_NAME)"
	@echo "══════════════════════════════════════════════════════"

# ══════════════════════════════════════════════════════════════
#                     DEPENDENCIES
# ══════════════════════════════════════════════════════════════

deps: deps-go deps-foundry ## Install all dependencies

deps-go: ## Install Go dependencies
	@echo "📦 Installing Go dependencies..."
	go mod download
	go mod tidy

deps-foundry: ## Install Foundry & Solidity dependencies
	@echo "📦 Installing Foundry toolchain..."
	@if ! command -v forge >/dev/null 2>&1; then \
		echo "  ⬇️  Foundry not found, installing..."; \
		curl -L https://foundry.paradigm.xyz | bash; \
		~/.foundry/bin/foundryup; \
	else \
		echo "  ✔ Foundry already installed: $$(forge --version)"; \
	fi
	@echo "📦 Installing Solidity dependencies (forge-std)..."
	cd contracts && forge install foundry-rs/forge-std --no-commit 2>/dev/null || true

# ══════════════════════════════════════════════════════════════
#                        LINT
# ══════════════════════════════════════════════════════════════

lint: ## Run Go vet
	@echo "🔍 Running go vet..."
	go vet ./...

fmt: ## Format Go code
	@echo "🎨 Formatting Go code..."
	go fmt ./...
	@if command -v forge >/dev/null 2>&1; then \
		echo "🎨 Formatting Solidity code..."; \
		cd contracts && forge fmt; \
	fi

# ══════════════════════════════════════════════════════════════
#                        TESTS
# ══════════════════════════════════════════════════════════════

test: test-go test-contracts ## Run all tests

test-go: ## Run Go tests with race detector
	@echo "🧪 Running Go tests..."
	go test -v -race -coverprofile=coverage.out ./...
	@echo ""
	@echo "📊 Coverage summary:"
	@go tool cover -func=coverage.out | tail -1

test-contracts: ## Run Foundry smart contract tests
	@echo "🧪 Running Solidity tests..."
	cd contracts && forge test -vvv

# ══════════════════════════════════════════════════════════════
#                        BUILD
# ══════════════════════════════════════════════════════════════

build: ## Build production binary
	@echo "🔨 Building $(BINARY_NAME)..."
	@mkdir -p $(BUILD_DIR)
	CGO_ENABLED=0 go build \
		-ldflags="$(LDFLAGS)" \
		-trimpath \
		-o $(BUILD_DIR)/$(BINARY_NAME) \
		./cmd/trader
	@echo "  ✔ Binary: $(BUILD_DIR)/$(BINARY_NAME) ($$(du -h $(BUILD_DIR)/$(BINARY_NAME) | cut -f1))"

# ══════════════════════════════════════════════════════════════
#                       DOCKER
# ══════════════════════════════════════════════════════════════

docker: ## Build Docker image
	@echo "🐳 Building Docker image..."
	docker build -t trader-dex-v2:$(VERSION) -t trader-dex-v2:latest .

docker-up: ## Start full stack (bot + Prometheus + Grafana)
	docker compose up -d

docker-down: ## Stop full stack
	docker compose down

# ══════════════════════════════════════════════════════════════
#                       UTILITY
# ══════════════════════════════════════════════════════════════

run: build ## Build and run in dry-run mode
	$(BUILD_DIR)/$(BINARY_NAME) -config config.example.yaml -dry-run -log-level debug

clean: ## Remove build artifacts
	@echo "🧹 Cleaning..."
	rm -rf $(BUILD_DIR) coverage.out
	cd contracts && rm -rf out cache

help: ## Show this help
	@grep -E '^[a-zA-Z_-]+:.*?## .*$$' $(MAKEFILE_LIST) | \
		awk 'BEGIN {FS = ":.*?## "}; {printf "  \033[36m%-18s\033[0m %s\n", $$1, $$2}'
