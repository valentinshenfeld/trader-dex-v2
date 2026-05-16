// Package execution implements the blockchain transaction manager for
// executing flash loan arbitrage trades on-chain.
package execution

import (
	"context"
	"crypto/ecdsa"
	"fmt"
	"log/slog"
	"math/big"
	"strings"
	"sync"
	"time"

	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/accounts/abi/bind"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/trader-dex-v2/internal/alpha"
	"github.com/trader-dex-v2/internal/risk"
)

// ══════════════════════════════════════════════════════════════════════
//                          CONFIG
// ══════════════════════════════════════════════════════════════════════

// ManagerConfig holds execution manager parameters.
type ManagerConfig struct {
	RPCURL            string
	PrivateRPCURL     string // Flashbots/private endpoint for MEV protection
	ChainID           int64
	VaultAddress      string
	PrivateKey        *ecdsa.PrivateKey
	MaxGasPriceGwei   uint64
	GasLimitBuffer    float64 // Multiplier for estimated gas (e.g., 1.2 = 20% buffer)
	ConfirmationBlks  int
	TxTimeout         time.Duration
	NonceRetryDelay   time.Duration
	MaxTxRetries      int
	UseFlashbots      bool
	FlashbotsEndpoint string
}

// ══════════════════════════════════════════════════════════════════════
//                     TradingVault ABI (minimal)
// ══════════════════════════════════════════════════════════════════════

const tradingVaultABIJSON = `[
	{
		"inputs": [
			{"internalType": "address", "name": "asset", "type": "address"},
			{"internalType": "uint256", "name": "amount", "type": "uint256"},
			{
				"components": [
					{"internalType": "address", "name": "tokenA", "type": "address"},
					{"internalType": "address", "name": "tokenB", "type": "address"},
					{"internalType": "uint256", "name": "amountIn", "type": "uint256"},
					{"internalType": "uint24", "name": "feeTierLeg1", "type": "uint24"},
					{"internalType": "uint24", "name": "feeTierLeg2", "type": "uint24"},
					{"internalType": "uint256", "name": "minProfit", "type": "uint256"}
				],
				"internalType": "struct TradingVault.ArbParams",
				"name": "arbParams",
				"type": "tuple"
			}
		],
		"name": "initiateFlashLoan",
		"outputs": [],
		"stateMutability": "nonpayable",
		"type": "function"
	}
]`

// ══════════════════════════════════════════════════════════════════════
//                     EXECUTION MANAGER
// ══════════════════════════════════════════════════════════════════════

// Manager handles on-chain transaction execution with gas management,
// nonce tracking, and MEV protection.
type Manager struct {
	mu          sync.Mutex
	cfg         ManagerConfig
	client      *ethclient.Client
	privClient  *ethclient.Client // Private RPC for MEV protection
	riskMgr     *risk.Manager
	logger      *slog.Logger
	vaultABI    abi.ABI
	senderAddr  common.Address
	nonce       uint64
	nonceInit   bool

	// Metrics
	txSentCount     prometheus.Counter
	txConfirmCount  prometheus.Counter
	txFailCount     prometheus.Counter
	txGasUsedHist   prometheus.Histogram
	txLatencyHist   prometheus.Histogram
}

// NewManager creates a new execution manager.
func NewManager(
	cfg ManagerConfig,
	riskMgr *risk.Manager,
	logger *slog.Logger,
	reg prometheus.Registerer,
) (*Manager, error) {
	// Parse ABI
	parsedABI, err := abi.JSON(strings.NewReader(tradingVaultABIJSON))
	if err != nil {
		return nil, fmt.Errorf("failed to parse vault ABI: %w", err)
	}

	// Derive sender address
	pubKey := cfg.PrivateKey.Public().(*ecdsa.PublicKey)
	senderAddr := crypto.PubkeyToAddress(*pubKey)

	m := &Manager{
		cfg:        cfg,
		riskMgr:    riskMgr,
		logger:     logger,
		vaultABI:   parsedABI,
		senderAddr: senderAddr,
	}

	if reg != nil {
		m.txSentCount = prometheus.NewCounter(prometheus.CounterOpts{
			Name: "exec_tx_sent_total",
			Help: "Total transactions sent",
		})
		m.txConfirmCount = prometheus.NewCounter(prometheus.CounterOpts{
			Name: "exec_tx_confirmed_total",
			Help: "Total transactions confirmed",
		})
		m.txFailCount = prometheus.NewCounter(prometheus.CounterOpts{
			Name: "exec_tx_failed_total",
			Help: "Total transactions that failed",
		})
		m.txGasUsedHist = prometheus.NewHistogram(prometheus.HistogramOpts{
			Name:    "exec_tx_gas_used",
			Help:    "Gas used per transaction",
			Buckets: prometheus.ExponentialBuckets(100_000, 2, 10),
		})
		m.txLatencyHist = prometheus.NewHistogram(prometheus.HistogramOpts{
			Name:    "exec_tx_latency_seconds",
			Help:    "Transaction confirmation latency in seconds",
			Buckets: []float64{1, 5, 10, 30, 60, 120},
		})
		reg.MustRegister(m.txSentCount, m.txConfirmCount, m.txFailCount, m.txGasUsedHist, m.txLatencyHist)
	}

	return m, nil
}

// Connect establishes connections to RPC endpoints.
func (m *Manager) Connect(ctx context.Context) error {
	var err error
	m.client, err = m.dialWithRetry(ctx, m.cfg.RPCURL)
	if err != nil {
		return fmt.Errorf("failed to connect to RPC: %w", err)
	}

	// Connect to private RPC if configured (for MEV protection)
	if m.cfg.UseFlashbots && m.cfg.PrivateRPCURL != "" {
		m.privClient, err = m.dialWithRetry(ctx, m.cfg.PrivateRPCURL)
		if err != nil {
			m.logger.Warn("failed to connect to private RPC, falling back to public", "error", err)
			m.privClient = m.client
		}
	} else {
		m.privClient = m.client
	}

	m.logger.Info("execution manager connected",
		"sender", m.senderAddr.Hex(),
		"chain_id", m.cfg.ChainID,
		"flashbots", m.cfg.UseFlashbots,
	)

	return nil
}

// ExecuteSignal converts an alpha signal into an on-chain flash loan transaction.
func (m *Manager) ExecuteSignal(ctx context.Context, signal alpha.SignalEvent, params FlashLoanParams) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	// Risk check
	if err := m.riskMgr.CanTrade(params.PositionSizeUSD); err != nil {
		return fmt.Errorf("risk check failed: %w", err)
	}

	m.logger.Info("executing signal",
		"signal", signal.Signal.String(),
		"z_score", signal.ZScore,
		"amount", params.Amount.String(),
	)

	// Build transaction data
	txData, err := m.buildFlashLoanTx(params)
	if err != nil {
		return fmt.Errorf("failed to build tx: %w", err)
	}

	// Send with retry
	var txHash common.Hash
	var lastErr error

	for attempt := 0; attempt <= m.cfg.MaxTxRetries; attempt++ {
		if attempt > 0 {
			m.logger.Warn("retrying transaction", "attempt", attempt)
			time.Sleep(m.cfg.NonceRetryDelay * time.Duration(1<<uint(attempt-1)))
		}

		txHash, err = m.sendTransaction(ctx, txData)
		if err != nil {
			lastErr = err
			if strings.Contains(err.Error(), "nonce") {
				// Nonce error — refresh and retry
				m.nonceInit = false
				continue
			}
			if m.txFailCount != nil {
				m.txFailCount.Inc()
			}
			continue
		}
		break
	}

	if err != nil {
		return fmt.Errorf("all tx attempts failed: %w", lastErr)
	}

	if m.txSentCount != nil {
		m.txSentCount.Inc()
	}

	m.logger.Info("transaction sent", "hash", txHash.Hex())

	// Wait for confirmation
	start := time.Now()
	receipt, err := m.waitForConfirmation(ctx, txHash)
	if err != nil {
		if m.txFailCount != nil {
			m.txFailCount.Inc()
		}
		return fmt.Errorf("tx confirmation failed: %w", err)
	}

	elapsed := time.Since(start).Seconds()

	if m.txConfirmCount != nil {
		m.txConfirmCount.Inc()
		m.txGasUsedHist.Observe(float64(receipt.GasUsed))
		m.txLatencyHist.Observe(elapsed)
	}

	m.logger.Info("transaction confirmed",
		"hash", txHash.Hex(),
		"block", receipt.BlockNumber.Uint64(),
		"gas_used", receipt.GasUsed,
		"status", receipt.Status,
		"latency_s", fmt.Sprintf("%.2f", elapsed),
	)

	return nil
}

// FlashLoanParams holds parameters for a flash loan execution.
type FlashLoanParams struct {
	Asset           common.Address
	Amount          *big.Int
	TokenA          common.Address
	TokenB          common.Address
	AmountIn        *big.Int
	FeeTierLeg1     uint32
	FeeTierLeg2     uint32
	MinProfit       *big.Int
	PositionSizeUSD float64
}

// buildFlashLoanTx encodes the initiateFlashLoan call.
func (m *Manager) buildFlashLoanTx(params FlashLoanParams) ([]byte, error) {
	// Build ArbParams struct
	type ArbParams struct {
		TokenA      common.Address
		TokenB      common.Address
		AmountIn    *big.Int
		FeeTierLeg1 *big.Int
		FeeTierLeg2 *big.Int
		MinProfit   *big.Int
	}

	arbParams := ArbParams{
		TokenA:      params.TokenA,
		TokenB:      params.TokenB,
		AmountIn:    params.AmountIn,
		FeeTierLeg1: big.NewInt(int64(params.FeeTierLeg1)),
		FeeTierLeg2: big.NewInt(int64(params.FeeTierLeg2)),
		MinProfit:   params.MinProfit,
	}

	data, err := m.vaultABI.Pack("initiateFlashLoan", params.Asset, params.Amount, arbParams)
	if err != nil {
		return nil, fmt.Errorf("failed to pack tx data: %w", err)
	}

	return data, nil
}

// sendTransaction creates, signs, and sends a transaction.
func (m *Manager) sendTransaction(ctx context.Context, data []byte) (common.Hash, error) {
	// Get nonce
	nonce, err := m.getNextNonce(ctx)
	if err != nil {
		return common.Hash{}, fmt.Errorf("nonce error: %w", err)
	}

	// Get gas price
	gasPrice, err := m.client.SuggestGasPrice(ctx)
	if err != nil {
		return common.Hash{}, fmt.Errorf("gas price error: %w", err)
	}

	// Cap gas price
	maxGas := new(big.Int).Mul(big.NewInt(int64(m.cfg.MaxGasPriceGwei)), big.NewInt(1e9))
	if gasPrice.Cmp(maxGas) > 0 {
		return common.Hash{}, fmt.Errorf("gas price %s exceeds max %s gwei", gasPrice.String(), maxGas.String())
	}

	// Estimate gas
	vaultAddr := common.HexToAddress(m.cfg.VaultAddress)
	estimatedGas, err := m.client.EstimateGas(ctx, ethereum.CallMsg{
		From: m.senderAddr,
		To:   &vaultAddr,
		Data: data,
	})
	if err != nil {
		return common.Hash{}, fmt.Errorf("gas estimation error: %w", err)
	}

	gasLimit := uint64(float64(estimatedGas) * m.cfg.GasLimitBuffer)

	// Create transaction
	tx := types.NewTransaction(
		nonce,
		vaultAddr,
		big.NewInt(0), // No ETH value
		gasLimit,
		gasPrice,
		data,
	)

	// Sign transaction
	chainID := big.NewInt(m.cfg.ChainID)
	signedTx, err := types.SignTx(tx, types.NewEIP155Signer(chainID), m.cfg.PrivateKey)
	if err != nil {
		return common.Hash{}, fmt.Errorf("signing error: %w", err)
	}

	// Send via private RPC if using Flashbots (MEV protection)
	client := m.client
	if m.cfg.UseFlashbots && m.privClient != nil {
		client = m.privClient
	}

	if err := client.SendTransaction(ctx, signedTx); err != nil {
		return common.Hash{}, fmt.Errorf("send error: %w", err)
	}

	m.nonce++
	return signedTx.Hash(), nil
}

// getNextNonce returns the next nonce, initializing from chain if needed.
func (m *Manager) getNextNonce(ctx context.Context) (uint64, error) {
	if !m.nonceInit {
		pending, err := m.client.PendingNonceAt(ctx, m.senderAddr)
		if err != nil {
			return 0, fmt.Errorf("failed to get pending nonce: %w", err)
		}
		m.nonce = pending
		m.nonceInit = true
	}
	return m.nonce, nil
}

// waitForConfirmation waits for transaction mining and confirmation.
func (m *Manager) waitForConfirmation(ctx context.Context, txHash common.Hash) (*types.Receipt, error) {
	ctx, cancel := context.WithTimeout(ctx, m.cfg.TxTimeout)
	defer cancel()

	receipt, err := bind.WaitMined(ctx, m.client, &types.Transaction{})
	if err != nil {
		// Fallback: poll manually
		return m.pollForReceipt(ctx, txHash)
	}

	if receipt.Status == 0 {
		return receipt, fmt.Errorf("transaction reverted")
	}

	return receipt, nil
}

// pollForReceipt manually polls for a transaction receipt.
func (m *Manager) pollForReceipt(ctx context.Context, txHash common.Hash) (*types.Receipt, error) {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("timeout waiting for tx %s", txHash.Hex())
		case <-ticker.C:
			receipt, err := m.client.TransactionReceipt(ctx, txHash)
			if err != nil {
				continue // Not mined yet
			}
			if receipt.Status == 0 {
				return receipt, fmt.Errorf("transaction reverted")
			}
			return receipt, nil
		}
	}
}

// dialWithRetry connects to an RPC endpoint with exponential backoff.
func (m *Manager) dialWithRetry(ctx context.Context, url string) (*ethclient.Client, error) {
	var client *ethclient.Client
	var err error

	for attempt := 0; attempt < m.cfg.MaxTxRetries; attempt++ {
		client, err = ethclient.DialContext(ctx, url)
		if err == nil {
			return client, nil
		}

		backoff := m.cfg.NonceRetryDelay * time.Duration(1<<uint(attempt))
		m.logger.Warn("RPC dial failed, retrying",
			"url", url,
			"attempt", attempt+1,
			"backoff", backoff,
			"error", err,
		)

		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(backoff):
		}
	}

	return nil, fmt.Errorf("failed to connect after %d attempts: %w", m.cfg.MaxTxRetries, err)
}

// Close disconnects from RPC endpoints.
func (m *Manager) Close() {
	if m.client != nil {
		m.client.Close()
	}
	if m.privClient != nil && m.privClient != m.client {
		m.privClient.Close()
	}
}
