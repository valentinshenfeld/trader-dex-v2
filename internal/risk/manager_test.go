package risk

import (
	"log/slog"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newTestLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))
}

func TestNewManager(t *testing.T) {
	cfg := DefaultManagerConfig()
	m := NewManager(cfg, 100_000.0, newTestLogger(), nil)

	assert.NotNil(t, m)
	assert.Equal(t, 100_000.0, m.currentEquity)
	assert.False(t, m.IsKilled())
}

func TestCanTrade_Allowed(t *testing.T) {
	cfg := DefaultManagerConfig()
	m := NewManager(cfg, 100_000.0, newTestLogger(), nil)

	err := m.CanTrade(5_000.0)
	assert.NoError(t, err)
}

func TestCanTrade_PositionTooLarge(t *testing.T) {
	cfg := DefaultManagerConfig()
	m := NewManager(cfg, 100_000.0, newTestLogger(), nil)

	err := m.CanTrade(15_000.0) // Exceeds MaxPositionUSD of 10k
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "exceeds max")
}

func TestCanTrade_MaxOpenPositions(t *testing.T) {
	cfg := DefaultManagerConfig()
	cfg.MaxOpenPositions = 2
	m := NewManager(cfg, 100_000.0, newTestLogger(), nil)

	// Open max positions
	require.NoError(t, m.OpenPosition(&Position{ID: "1", Symbol: "ETH", Side: "long", Size: 1}))
	require.NoError(t, m.OpenPosition(&Position{ID: "2", Symbol: "BTC", Side: "long", Size: 1}))

	err := m.CanTrade(1000.0)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "max open positions")
}

func TestKillSwitch_Drawdown(t *testing.T) {
	cfg := ManagerConfig{
		MaxDrawdownPct:   5.0,
		MaxPositionUSD:   10_000.0,
		MaxDailyLossUSD:  50_000.0, // Set high so drawdown triggers first
		CooldownPeriod:   1 * time.Minute,
		MaxOpenPositions: 5,
	}
	m := NewManager(cfg, 100_000.0, newTestLogger(), nil)

	// Simulate 6% drawdown (exceeds 5% max)
	m.UpdateEquity(94_000.0)

	assert.True(t, m.IsKilled())
	assert.InDelta(t, 6.0, m.GetDrawdownPct(), 0.1)

	// Verify trading is blocked
	err := m.CanTrade(1000.0)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "kill switch")
}

func TestKillSwitch_DailyLoss(t *testing.T) {
	cfg := ManagerConfig{
		MaxDrawdownPct:   50.0, // Set high so daily loss triggers first
		MaxPositionUSD:   10_000.0,
		MaxDailyLossUSD:  500.0,
		CooldownPeriod:   1 * time.Minute,
		MaxOpenPositions: 5,
	}
	m := NewManager(cfg, 100_000.0, newTestLogger(), nil)

	// Simulate $600 daily loss
	m.UpdateEquity(99_400.0)

	assert.True(t, m.IsKilled())
}

func TestKillSwitch_Reset(t *testing.T) {
	cfg := DefaultManagerConfig()
	m := NewManager(cfg, 100_000.0, newTestLogger(), nil)

	// Trigger kill switch
	m.UpdateEquity(90_000.0)
	assert.True(t, m.IsKilled())

	// Reset
	m.ResetKillSwitch()
	assert.False(t, m.IsKilled())
}

func TestPeakEquity_Tracking(t *testing.T) {
	cfg := DefaultManagerConfig()
	cfg.MaxDrawdownPct = 50.0 // High to not trigger kill
	cfg.MaxDailyLossUSD = 100_000.0
	m := NewManager(cfg, 100_000.0, newTestLogger(), nil)

	m.UpdateEquity(110_000.0)
	m.UpdateEquity(105_000.0)

	// Drawdown should be from peak (110k), not initial (100k)
	// Drawdown = (110000 - 105000) / 110000 * 100 = 4.545%
	assert.InDelta(t, 4.545, m.GetDrawdownPct(), 0.1)
}

func TestOpenAndClosePosition(t *testing.T) {
	cfg := DefaultManagerConfig()
	m := NewManager(cfg, 100_000.0, newTestLogger(), nil)

	// Open
	pos := &Position{
		ID:       "test-1",
		Symbol:   "ETHUSDT",
		Side:     "long",
		Size:     10.0,
		EntryPx:  2000.0,
		OpenedAt: time.Now(),
	}
	require.NoError(t, m.OpenPosition(pos))

	positions := m.GetPositions()
	assert.Len(t, positions, 1)

	// Close with profit
	closed, err := m.ClosePosition("test-1", 2100.0)
	require.NoError(t, err)
	assert.InDelta(t, 1000.0, closed.PnL, 0.01) // (2100-2000) * 10

	positions = m.GetPositions()
	assert.Len(t, positions, 0)
}

func TestClosePosition_Short(t *testing.T) {
	cfg := DefaultManagerConfig()
	m := NewManager(cfg, 100_000.0, newTestLogger(), nil)

	pos := &Position{
		ID:      "short-1",
		Symbol:  "BTCUSDT",
		Side:    "short",
		Size:    1.0,
		EntryPx: 50_000.0,
	}
	require.NoError(t, m.OpenPosition(pos))

	closed, err := m.ClosePosition("short-1", 49_000.0)
	require.NoError(t, err)
	assert.InDelta(t, 1000.0, closed.PnL, 0.01) // Short profit: (50000-49000) * 1
}

func TestClosePosition_NotFound(t *testing.T) {
	cfg := DefaultManagerConfig()
	m := NewManager(cfg, 100_000.0, newTestLogger(), nil)

	_, err := m.ClosePosition("nonexistent", 100.0)
	assert.Error(t, err)
}

func TestOpenPosition_MaxReached(t *testing.T) {
	cfg := DefaultManagerConfig()
	cfg.MaxOpenPositions = 1
	m := NewManager(cfg, 100_000.0, newTestLogger(), nil)

	require.NoError(t, m.OpenPosition(&Position{ID: "1", Symbol: "ETH", Side: "long", Size: 1}))

	err := m.OpenPosition(&Position{ID: "2", Symbol: "BTC", Side: "long", Size: 1})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "max open positions")
}
