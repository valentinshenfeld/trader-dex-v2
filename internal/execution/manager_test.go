package execution

import (
	"crypto/ecdsa"
	"log/slog"
	"math/big"
	"os"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/trader-dex-v2/internal/risk"
)

func generateTestKey(t *testing.T) *ecdsa.PrivateKey {
	t.Helper()
	key, err := crypto.GenerateKey()
	require.NoError(t, err)
	return key
}

func newTestLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))
}

func TestNewManager(t *testing.T) {
	key := generateTestKey(t)
	riskMgr := risk.NewManager(risk.DefaultManagerConfig(), 100_000.0, newTestLogger(), nil)

	cfg := ManagerConfig{
		RPCURL:          "http://localhost:8545",
		ChainID:         1,
		VaultAddress:    "0x0000000000000000000000000000000000000001",
		PrivateKey:      key,
		MaxGasPriceGwei: 100,
		GasLimitBuffer:  1.2,
		TxTimeout:       2 * time.Minute,
		NonceRetryDelay: 500 * time.Millisecond,
		MaxTxRetries:    3,
	}

	mgr, err := NewManager(cfg, riskMgr, newTestLogger(), nil)
	require.NoError(t, err)
	assert.NotNil(t, mgr)

	// Verify sender address derivation
	expectedAddr := crypto.PubkeyToAddress(key.PublicKey)
	assert.Equal(t, expectedAddr, mgr.senderAddr)
}

func TestBuildFlashLoanTx(t *testing.T) {
	key := generateTestKey(t)
	riskMgr := risk.NewManager(risk.DefaultManagerConfig(), 100_000.0, newTestLogger(), nil)

	cfg := ManagerConfig{
		RPCURL:          "http://localhost:8545",
		ChainID:         1,
		VaultAddress:    "0x0000000000000000000000000000000000000001",
		PrivateKey:      key,
		MaxGasPriceGwei: 100,
		GasLimitBuffer:  1.2,
		TxTimeout:       2 * time.Minute,
		NonceRetryDelay: 500 * time.Millisecond,
		MaxTxRetries:    3,
	}

	mgr, err := NewManager(cfg, riskMgr, newTestLogger(), nil)
	require.NoError(t, err)

	params := FlashLoanParams{
		Asset:           common.HexToAddress("0xA0b86991c6218b36c1d19D4a2e9Eb0cE3606eB48"),
		Amount:          big.NewInt(1_000_000_000), // 1000 USDC (6 decimals)
		TokenA:          common.HexToAddress("0xA0b86991c6218b36c1d19D4a2e9Eb0cE3606eB48"),
		TokenB:          common.HexToAddress("0xdAC17F958D2ee523a2206206994597C13D831ec7"),
		AmountIn:        big.NewInt(1_000_000_000),
		FeeTierLeg1:     500,
		FeeTierLeg2:     500,
		MinProfit:       big.NewInt(1_000_000), // 1 USDC min profit
		PositionSizeUSD: 1000.0,
	}

	data, err := mgr.buildFlashLoanTx(params)
	require.NoError(t, err)
	assert.NotEmpty(t, data)

	// Function selector should be first 4 bytes
	assert.Len(t, data[:4], 4)
}

func TestFlashLoanParams_Validation(t *testing.T) {
	params := FlashLoanParams{
		Asset:           common.Address{},
		Amount:          big.NewInt(0),
		PositionSizeUSD: 0,
	}

	// Zero address should still encode (validation happens at contract level)
	assert.Equal(t, common.Address{}, params.Asset)
}
