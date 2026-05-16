# Trader-DEX-V2

Production-ready Algorithmic Trading System for Crypto Spot Market with integrated DeFi Flash Loans.

---

## System Architecture

```
                        ┌─────────────────────────────────────────┐
                        │          EXCHANGE (Binance)              │
                        │  Real-time L2 Order Book via WebSocket  │
                        └──────────────────┬──────────────────────┘
                                           │
                                    WSS depth@100ms
                                    (incremental updates)
                                           │
                                           ▼
┌──────────────────────────────────────────────────────────────────────────────┐
│                            GO ENGINE (main loop)                            │
│                                                                              │
│  ┌─────────────────────┐    Market data flows through an async worker pool   │
│  │  WebSocket Connector │    with non-blocking channel dispatching.           │
│  │                      │                                                    │
│  │  • Async Worker Pool │                                                    │
│  │    (4 goroutines)    │                                                    │
│  │  • Exp. Backoff      │                                                    │
│  │    Reconnection      │                                                    │
│  │  • Ping/Pong         ├──── updates ────┐                                  │
│  │    Keepalive         │                  │                                  │
│  └─────────────────────┘                  ▼                                  │
│                              ┌──────────────────────┐                        │
│                              │  L2 Order Book (×2)   │                       │
│                              │                       │                       │
│                              │  • RWMutex-guarded    │                       │
│                              │  • Sorted bids/asks   │                       │
│                              │  • GetBestQuote()     │                       │
│                              │  • ProcessUpdate()    │                       │
│                              │  • Stale-seq filter   │                       │
│                              └───────┬───────────────┘                       │
│                                      │                                       │
│                              midPrice(A), midPrice(B)                        │
│                                      │                                       │
│                                      ▼                                       │
│                         ┌──────────────────────────┐                         │
│                         │      Alpha Engine         │                        │
│                         │   (Stat-Arb Strategy)     │                        │
│                         │                           │                        │
│                         │  1. Log Spread:           │                        │
│                         │     s = ln(pA) - ln(pB)   │                        │
│                         │                           │                        │
│                         │  2. Rolling Z-Score:      │                        │
│                         │     z = (s - μ) / σ       │                        │
│                         │     (circular buffer,     │                        │
│                         │      O(1) mean/stddev)    │                        │
│                         │                           │                        │
│                         │  3. Signal Generation:    │                        │
│                         │     z > +2  → SELL_A_BUY_B│                        │
│                         │     z < -2  → BUY_A_SELL_B│                        │
│                         │     |z| < 0.5 → CLOSE     │                        │
│                         └────────────┬──────────────┘                        │
│                                      │                                       │
│                               SignalEvent                                    │
│                                      │                                       │
│                                      ▼                                       │
│                         ┌──────────────────────────┐                         │
│                         │     Risk Manager          │                        │
│                         │                           │                        │
│                         │  ✓ Drawdown < 5% ?        │── NO ──▶ ⛔ KILL       │
│                         │  ✓ Daily Loss < $500 ?    │          SWITCH        │
│                         │  ✓ Position < $10k ?      │          (blocks all   │
│                         │  ✓ Open Positions < 3 ?   │           trading)     │
│                         │                           │                        │
│                         └────────────┬──────────────┘                        │
│                                      │                                       │
│                                 APPROVED                                     │
│                                      │                                       │
│                                      ▼                                       │
│                         ┌──────────────────────────┐                         │
│                         │   Execution Manager       │                        │
│                         │                           │                        │
│                         │  • Build FlashLoan TX     │                        │
│                         │  • Gas price cap check    │                        │
│                         │  • Nonce management       │                        │
│                         │  • Sign with ECDSA key    │                        │
│                         │  • Send via Flashbots     │                        │
│                         │    (MEV protection)       │                        │
│                         │  • Retry with exp backoff │                        │
│                         │  • Wait for confirmation  │                        │
│                         └────────────┬──────────────┘                        │
│                                      │                                       │
└──────────────────────────────────────┼───────────────────────────────────────┘
                                       │
                              Signed Transaction
                            (via Private/Flashbots RPC)
                                       │
                                       ▼
┌──────────────────────────────────────────────────────────────────────────────┐
│                        ETHEREUM / L2 BLOCKCHAIN                              │
│                                                                              │
│  ┌─────────────────────────────────────────────────────────────────────────┐ │
│  │                      TradingVault.sol (Solidity 0.8.28)                 │ │
│  │                                                                         │ │
│  │   initiateFlashLoan(asset, amount, arbParams)                           │ │
│  │          │                                                              │ │
│  │          ▼                                                              │ │
│  │   ┌─────────────────────────────────────────────┐                       │ │
│  │   │          Aave V3 Lending Pool               │                       │ │
│  │   │                                             │                       │ │
│  │   │   flashLoanSimple() → lends tokens          │                       │ │
│  │   │   (0.09% premium fee)                       │                       │ │
│  │   └──────────────────┬──────────────────────────┘                       │ │
│  │                      │                                                  │ │
│  │              borrowed tokens                                            │ │
│  │                      │                                                  │ │
│  │                      ▼                                                  │ │
│  │   executeOperation() callback:                                          │ │
│  │          │                                                              │ │
│  │          ├──▶ LEG 1: Swap tokenA → tokenB  (Uniswap V3)                │ │
│  │          │          amountOutMinimum = slippage-protected               │ │
│  │          │                                                              │ │
│  │          ├──▶ LEG 2: Swap tokenB → tokenA  (Uniswap V3)                │ │
│  │          │          amountOutMinimum = slippage-protected               │ │
│  │          │                                                              │ │
│  │          ├──▶ PROFIT CHECK: final balance > borrowed + premium + minProfit│ │
│  │          │          ✗ revert InsufficientProfit()                        │ │
│  │          │                                                              │ │
│  │          └──▶ REPAY: approve & return (amount + premium) to Aave Pool   │ │
│  │                                                                         │ │
│  │   Security: ReentrancyGuard │ onlyPool │ onlyInitiator │ Ownable        │ │
│  └─────────────────────────────────────────────────────────────────────────┘ │
│                                                                              │
└──────────────────────────────────────────────────────────────────────────────┘
                                       │
                              Profit stays in Vault
                                       │
                                       ▼
┌──────────────────────────────────────────────────────────────────────────────┐
│                          MONITORING STACK                                     │
│                                                                              │
│   Go Engine ──── :9090/metrics ────▶ Prometheus ────▶ Grafana                │
│                                     (scrape 5s)      (12 panels)             │
│                                                                              │
│   Tracked Metrics:                                                           │
│   • orderbook_spread_bps          • alpha_z_score                            │
│   • orderbook_update_latency_μs   • alpha_signals_total                      │
│   • risk_equity_usd               • risk_drawdown_pct                        │
│   • risk_kill_switch_active       • exec_tx_sent/confirmed/failed            │
│   • ws_messages_total             • ws_reconnects_total                      │
└──────────────────────────────────────────────────────────────────────────────┘
```

### Data Flow Summary

```
Exchange ──WSS──▶ Connector ──ch──▶ OrderBook ──midPx──▶ Alpha ──signal──▶ Risk ──approved──▶ Executor ──tx──▶ Blockchain
                   (4 workers)      (RWMutex)             (Z-Score)         (Kill Switch)      (Flashbots)      (Flash Loan)
```

---

## Tech Stack

| Component | Technology |
|-----------|-----------|
| Backend | Go 1.22 (high-concurrency engine) |
| Smart Contracts | Solidity 0.8.28 (Foundry) |
| Leverage | Aave V3 Flash Loans |
| DEX | Uniswap V3 / PancakeSwap |
| Strategy | Statistical Arbitrage (Z-Score Mean Reversion) |
| Monitoring | Prometheus + Grafana |
| MEV Protection | Flashbots private RPC |
| CI/CD | GitHub Actions |

---

## Quick Start

### Prerequisites
- Go 1.22+
- [Foundry](https://book.getfoundry.sh/getting-started/installation)
- Docker & Docker Compose

### 1. Configuration
```bash
cp .env.example .env
cp config.example.yaml config.yaml
# Edit both files with your values
```

### 2. One-Command Build (Recommended)
```bash
make all
```
This runs the full pipeline: **install deps → lint → test (Go + Solidity) → build binary**.

---

## Make Commands

| Command | Description |
|---------|-------------|
| `make all` | 🚀 Full pipeline: deps → lint → test → build |
| `make deps` | 📦 Install all dependencies (Go + Foundry + forge-std) |
| `make deps-go` | 📦 Install Go dependencies only |
| `make deps-foundry` | 📦 Install Foundry toolchain + forge-std |
| `make lint` | 🔍 Run `go vet` on all packages |
| `make fmt` | 🎨 Format Go + Solidity code |
| `make test` | 🧪 Run all tests (Go with race detector + Foundry) |
| `make test-go` | 🧪 Run Go tests only (`-race -coverprofile`) |
| `make test-contracts` | 🧪 Run Foundry smart contract tests only |
| `make build` | 🔨 Build optimized production binary → `build/trader` |
| `make run` | ▶️ Build and run in dry-run mode |
| `make docker` | 🐳 Build Docker image |
| `make docker-up` | 🐳 Start full stack (Bot + Prometheus + Grafana) |
| `make docker-down` | 🐳 Stop full stack |
| `make clean` | 🧹 Remove build artifacts and caches |
| `make help` | ❓ Show all available commands |

---

## Manual Commands

### Run Tests Separately

**Go Tests:**
```bash
go test -v -race ./...
```

**Smart Contract Tests:**
```bash
cd contracts
forge install foundry-rs/forge-std --no-commit
forge test -vvv
```

### Run Locally (Dry Run)
```bash
go run ./cmd/trader -config config.yaml -dry-run -log-level debug
```

### Run with Docker Compose
```bash
docker compose up -d
```

Access:
- **Metrics**: http://localhost:9090/metrics
- **Prometheus**: http://localhost:9091
- **Grafana**: http://localhost:3000 (admin / trader123)

---

## Project Structure

```
├── cmd/trader/          # Application entrypoint
├── internal/
│   ├── config/          # YAML configuration
│   ├── orderbook/       # L2 WebSocket connector + order book
│   ├── alpha/           # Statistical arbitrage engine
│   ├── risk/            # Risk manager + kill switch
│   ├── execution/       # On-chain transaction manager
│   └── metrics/         # Prometheus exporter
├── contracts/
│   ├── src/             # Solidity contracts
│   └── test/            # Foundry tests
├── monitoring/
│   ├── prometheus.yml   # Prometheus config
│   └── grafana/         # Grafana dashboards
├── Dockerfile           # Multi-stage build
├── docker-compose.yml   # Full stack
├── Makefile             # Build automation
└── .github/workflows/   # CI/CD
```

---

## Strategy: Statistical Arbitrage

The engine monitors two correlated token pairs and trades mean reversion:

1. **Calculate Log Spread**: `spread = ln(priceA) - ln(priceB)`
2. **Rolling Z-Score**: `z = (spread - mean) / stddev`
3. **Signal Generation**:
   - `Z > +2.0` → Sell A, Buy B (spread too high)
   - `Z < -2.0` → Buy A, Sell B (spread too low)
   - `|Z| < 0.5` → Close all positions (reverted to mean)

---

## Risk Controls

| Control | Default | Description |
|---------|---------|-------------|
| Max Drawdown | 5% | Kill switch triggers at 5% drawdown from peak |
| Max Daily Loss | $500 | Stops trading after $500 daily loss |
| Max Position | $10,000 | Per-trade size limit |
| Max Open Positions | 3 | Simultaneous position limit |
| Cooldown | 30s | Pause after kill switch before manual reset |

---

## License

MIT
