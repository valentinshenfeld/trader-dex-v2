# Trader-DEX-V2

Production-ready Algorithmic Trading System for Crypto Spot Market with integrated DeFi Flash Loans.

## Architecture

```
┌────────────────────────────────────────────────────────────┐
│                    TRADER-DEX-V2                            │
├──────────────┬──────────────┬──────────────┬───────────────┤
│  WebSocket   │    Alpha     │    Risk      │  Execution    │
│  Connector   │    Engine    │   Manager    │   Manager     │
│              │              │              │               │
│ • L2 Order   │ • Log Spread │ • Kill Switch│ • Flash Loan  │
│   Book       │ • Z-Score    │ • Drawdown   │ • Gas Mgmt    │
│ • Worker     │ • Signal     │ • Daily Loss │ • Nonce Track  │
│   Pool       │   Generation │ • Position   │ • MEV Protect  │
│ • RWMutex    │              │   Limits     │   (Flashbots)  │
└──────┬───────┴──────┬───────┴──────┬───────┴───────┬───────┘
       │              │              │               │
       └──────────────┴──────────────┴───────────────┘
                              │
                    ┌─────────┴─────────┐
                    │   TradingVault    │
                    │   (Solidity)      │
                    │                   │
                    │ • Aave V3 Flash   │
                    │   Loan            │
                    │ • Uniswap V3      │
                    │   Atomic Swaps    │
                    │ • Reentrancy      │
                    │   Guard           │
                    └───────────────────┘
```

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

### 2. Run Tests

**Go Tests:**
```bash
go test -v -race ./...
```

**Smart Contract Tests:**
```bash
cd contracts
forge install
forge test -vvv
```

### 3. Run Locally (Dry Run)
```bash
go run ./cmd/trader -config config.yaml -dry-run -log-level debug
```

### 4. Run with Docker Compose
```bash
docker compose up -d
```

Access:
- **Metrics**: http://localhost:9090/metrics
- **Prometheus**: http://localhost:9091
- **Grafana**: http://localhost:3000 (admin / trader123)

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
└── .github/workflows/   # CI/CD
```

## Strategy: Statistical Arbitrage

The engine monitors two correlated token pairs and trades mean reversion:

1. **Calculate Log Spread**: `spread = ln(priceA) - ln(priceB)`
2. **Rolling Z-Score**: `z = (spread - mean) / stddev`
3. **Signal Generation**:
   - `Z > +2.0` → Sell A, Buy B (spread too high)
   - `Z < -2.0` → Buy A, Sell B (spread too low)
   - `|Z| < 0.5` → Close all positions (reverted to mean)

## Risk Controls

| Control | Default | Description |
|---------|---------|-------------|
| Max Drawdown | 5% | Kill switch triggers at 5% drawdown from peak |
| Max Daily Loss | $500 | Stops trading after $500 daily loss |
| Max Position | $10,000 | Per-trade size limit |
| Max Open Positions | 3 | Simultaneous position limit |
| Cooldown | 30s | Pause after kill switch before manual reset |

## License

MIT
