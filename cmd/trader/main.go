// Trader-DEX-V2: Algorithmic Trading System for Crypto Spot Market
// with integrated DeFi Flash Loans.
//
// This is the main entry point for the trading bot. It orchestrates
// all subsystems: WebSocket connector, alpha engine, risk manager,
// execution manager, and metrics server.
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/ethereum/go-ethereum/crypto"
	"github.com/trader-dex-v2/internal/alpha"
	"github.com/trader-dex-v2/internal/config"
	"github.com/trader-dex-v2/internal/execution"
	"github.com/trader-dex-v2/internal/metrics"
	"github.com/trader-dex-v2/internal/orderbook"
	"github.com/trader-dex-v2/internal/risk"
)

const banner = `
╔══════════════════════════════════════════════════════════════╗
║                     TRADER-DEX-V2                            ║
║          Algorithmic Trading • DeFi Flash Loans              ║
║         Statistical Arbitrage • Aave V3 + Uniswap V3        ║
╚══════════════════════════════════════════════════════════════╝
`

func main() {
	// Parse flags
	configPath := flag.String("config", "config.yaml", "Path to configuration file")
	logLevel := flag.String("log-level", "info", "Log level (debug, info, warn, error)")
	dryRun := flag.Bool("dry-run", false, "Run in dry-run mode (no on-chain execution)")
	flag.Parse()

	// Setup structured logging
	var level slog.Level
	switch *logLevel {
	case "debug":
		level = slog.LevelDebug
	case "warn":
		level = slog.LevelWarn
	case "error":
		level = slog.LevelError
	default:
		level = slog.LevelInfo
	}

	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{
		Level:     level,
		AddSource: true,
	}))

	fmt.Print(banner)
	logger.Info("starting trader-dex-v2",
		"config", *configPath,
		"dry_run", *dryRun,
	)

	// Load configuration
	cfg, err := config.Load(*configPath)
	if err != nil {
		logger.Error("failed to load config", "error", err)
		os.Exit(1)
	}

	// Context with graceful shutdown
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)

	// ── 1. Start Metrics Server ──
	var metricsServer *metrics.Server
	if cfg.Metrics.Enabled {
		metricsServer = metrics.NewServer(cfg.Metrics.Port, cfg.Metrics.Path, logger)
		if err := metricsServer.Start(); err != nil {
			logger.Error("failed to start metrics server", "error", err)
			os.Exit(1)
		}
		logger.Info("metrics server started", "port", cfg.Metrics.Port)
	}

	reg := metricsServer.Registry()

	// ── 2. Start WebSocket Connector ──
	symbols := make([]string, len(cfg.Pairs))
	for i, p := range cfg.Pairs {
		symbols[i] = p.Symbol
	}

	connector := orderbook.NewConnector(orderbook.ConnectorConfig{
		URL:            cfg.Exchange.WebSocketURL,
		Symbols:        symbols,
		WorkerPoolSize: 4,
		ReconnectDelay: cfg.Exchange.ReconnectDelay,
		PingInterval:   cfg.Exchange.PingInterval,
		MaxRetries:     cfg.Exchange.MaxRetries,
		BufferSize:     8192,
	}, logger, reg)

	if err := connector.Start(ctx); err != nil {
		logger.Error("failed to start connector", "error", err)
		os.Exit(1)
	}

	// ── 3. Initialize Risk Manager ──
	riskMgr := risk.NewManager(risk.ManagerConfig{
		MaxDrawdownPct:   cfg.Risk.MaxDrawdownPct,
		MaxPositionUSD:   cfg.Risk.MaxPositionUSD,
		MaxDailyLossUSD:  cfg.Risk.MaxDailyLossUSD,
		CooldownPeriod:   cfg.Risk.CooldownPeriod,
		MaxOpenPositions: cfg.Risk.MaxOpenPositions,
	}, 100_000.0, logger, reg) // Initial equity from config or on-chain

	// ── 4. Initialize Alpha Engine (for first pair) ──
	if len(cfg.Pairs) < 2 {
		logger.Error("at least 2 trading pairs required for statistical arbitrage")
		os.Exit(1)
	}

	bookA, err := connector.GetOrderBook(cfg.Pairs[0].Symbol)
	if err != nil {
		logger.Error("failed to get order book A", "error", err)
		os.Exit(1)
	}
	bookB, err := connector.GetOrderBook(cfg.Pairs[1].Symbol)
	if err != nil {
		logger.Error("failed to get order book B", "error", err)
		os.Exit(1)
	}

	alphaEngine := alpha.NewEngine(alpha.EngineConfig{
		WindowSize:   cfg.Alpha.WindowSize,
		EntryZScore:  cfg.Alpha.EntryZScore,
		ExitZScore:   cfg.Alpha.ExitZScore,
		LookbackBars: cfg.Alpha.LookbackBars,
		MinSpread:    cfg.Alpha.MinSpread,
		MaxSpread:    cfg.Alpha.MaxSpread,
	}, bookA, bookB, logger, reg)

	// ── 5. Initialize Execution Manager ──
	var execMgr *execution.Manager
	if !*dryRun {
		pkHex := os.Getenv(cfg.Blockchain.PrivateKeyEnvVar)
		if pkHex == "" {
			logger.Error("private key environment variable not set", "var", cfg.Blockchain.PrivateKeyEnvVar)
			os.Exit(1)
		}

		privateKey, err := crypto.HexToECDSA(pkHex)
		if err != nil {
			logger.Error("invalid private key", "error", err)
			os.Exit(1)
		}

		execMgr, err = execution.NewManager(execution.ManagerConfig{
			RPCURL:            cfg.Blockchain.RPCURL,
			PrivateRPCURL:     cfg.Blockchain.PrivateRPCURL,
			ChainID:           cfg.Blockchain.ChainID,
			VaultAddress:      cfg.Blockchain.VaultAddress,
			PrivateKey:        privateKey,
			MaxGasPriceGwei:   cfg.Execution.MaxGasPriceGwei,
			GasLimitBuffer:    cfg.Execution.GasLimitBuffer,
			ConfirmationBlks:  cfg.Execution.ConfirmationBlks,
			TxTimeout:         cfg.Execution.TxTimeout,
			NonceRetryDelay:   cfg.Execution.NonceRetryDelay,
			MaxTxRetries:      cfg.Execution.MaxTxRetries,
			UseFlashbots:      cfg.Execution.UseFlashbots,
			FlashbotsEndpoint: cfg.Execution.FlashbotsEndpoint,
		}, riskMgr, logger, reg)
		if err != nil {
			logger.Error("failed to create execution manager", "error", err)
			os.Exit(1)
		}

		if err := execMgr.Connect(ctx); err != nil {
			logger.Error("failed to connect execution manager", "error", err)
			os.Exit(1)
		}
		defer execMgr.Close()
	} else {
		logger.Warn("running in DRY-RUN mode — no on-chain execution")
	}

	// ── 6. Main Trading Loop ──
	tickRate := time.Duration(cfg.Alpha.UpdateRateMs) * time.Millisecond
	if tickRate <= 0 {
		tickRate = 100 * time.Millisecond
	}
	ticker := time.NewTicker(tickRate)
	defer ticker.Stop()

	logger.Info("trading loop started",
		"tick_rate", tickRate,
		"pair_a", cfg.Pairs[0].Symbol,
		"pair_b", cfg.Pairs[1].Symbol,
		"entry_z", cfg.Alpha.EntryZScore,
		"exit_z", cfg.Alpha.ExitZScore,
		"max_drawdown", cfg.Risk.MaxDrawdownPct,
	)

	for {
		select {
		case sig := <-sigCh:
			logger.Info("shutdown signal received", "signal", sig)
			cancel()

			// Graceful shutdown
			shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer shutdownCancel()

			if metricsServer != nil {
				_ = metricsServer.Shutdown(shutdownCtx)
			}

			logger.Info("shutdown complete")
			return

		case <-ctx.Done():
			return

		case <-ticker.C:
			// Check kill switch
			if riskMgr.IsKilled() {
				continue
			}

			// Run alpha engine tick
			evt, err := alphaEngine.Tick()
			if err != nil {
				logger.Debug("alpha tick error", "error", err)
				continue
			}

			if evt == nil {
				continue
			}

			logger.Info("signal received",
				"signal", evt.Signal.String(),
				"z_score", fmt.Sprintf("%.4f", evt.ZScore),
				"spread", fmt.Sprintf("%.6f", evt.Spread),
			)

			// Execute signal (if not dry-run)
			if execMgr != nil && evt.Signal != alpha.ClosePositions {
				// In production, you'd build FlashLoanParams from the signal
				// and token addresses from config
				logger.Info("would execute on-chain",
					"signal", evt.Signal.String(),
				)
			}
		}
	}
}
