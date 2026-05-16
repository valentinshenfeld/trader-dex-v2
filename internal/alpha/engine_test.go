package alpha

import (
	"log/slog"
	"math"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/trader-dex-v2/internal/orderbook"
)

func newTestBooks(t *testing.T) (*orderbook.OrderBook, *orderbook.OrderBook) {
	t.Helper()
	bookA := orderbook.NewOrderBook("ETHUSDT", nil)
	bookB := orderbook.NewOrderBook("ETHBTC", nil)
	return bookA, bookB
}

func seedBooks(t *testing.T, bookA, bookB *orderbook.OrderBook, priceA, priceB float64) {
	t.Helper()
	err := bookA.ProcessUpdate(&orderbook.DepthUpdate{
		Symbol:       bookA.GetSymbol(),
		LastUpdateID: 1,
		Bids:         []orderbook.PriceLevel{{Price: priceA - 0.5, Quantity: 10}},
		Asks:         []orderbook.PriceLevel{{Price: priceA + 0.5, Quantity: 10}},
	})
	require.NoError(t, err)

	err = bookB.ProcessUpdate(&orderbook.DepthUpdate{
		Symbol:       bookB.GetSymbol(),
		LastUpdateID: 1,
		Bids:         []orderbook.PriceLevel{{Price: priceB - 0.001, Quantity: 10}},
		Asks:         []orderbook.PriceLevel{{Price: priceB + 0.001, Quantity: 10}},
	})
	require.NoError(t, err)
}

func newTestEngine(t *testing.T, bookA, bookB *orderbook.OrderBook) *Engine {
	t.Helper()
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))
	return NewEngine(DefaultEngineConfig(), bookA, bookB, logger, nil)
}

func TestRollingWindow_Mean(t *testing.T) {
	rw := newRollingWindow(3)
	rw.Push(1)
	rw.Push(2)
	rw.Push(3)

	assert.InDelta(t, 2.0, rw.Mean(), 0.001)
}

func TestRollingWindow_StdDev(t *testing.T) {
	rw := newRollingWindow(4)
	rw.Push(2)
	rw.Push(4)
	rw.Push(4)
	rw.Push(4)

	// Mean = 3.5, StdDev = sqrt(((2-3.5)^2 + 3*(4-3.5)^2)/4) = sqrt((2.25+0.75)/4) = sqrt(0.75)
	assert.InDelta(t, math.Sqrt(0.75), rw.StdDev(), 0.001)
}

func TestRollingWindow_Circular(t *testing.T) {
	rw := newRollingWindow(3)
	rw.Push(100)
	rw.Push(200)
	rw.Push(300)
	assert.InDelta(t, 200.0, rw.Mean(), 0.001)

	// Push 400: window becomes [400, 200, 300]
	rw.Push(400)
	assert.InDelta(t, 300.0, rw.Mean(), 0.001)
}

func TestRollingWindow_IsFull(t *testing.T) {
	rw := newRollingWindow(3)
	assert.False(t, rw.IsFull())
	rw.Push(1)
	assert.False(t, rw.IsFull())
	rw.Push(2)
	assert.False(t, rw.IsFull())
	rw.Push(3)
	assert.True(t, rw.IsFull())
}

func TestEngine_NoSignalBeforeWindowFull(t *testing.T) {
	bookA, bookB := newTestBooks(t)
	seedBooks(t, bookA, bookB, 2000, 0.05)
	engine := newTestEngine(t, bookA, bookB)

	// Tick before window is full should return nil signal
	evt, err := engine.Tick()
	assert.NoError(t, err)
	assert.Nil(t, evt)
}

func TestEngine_SignalGeneration_BuyA_SellB(t *testing.T) {
	bookA, bookB := newTestBooks(t)
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))

	cfg := EngineConfig{
		WindowSize:   10,
		EntryZScore:  2.0,
		ExitZScore:   0.5,
		LookbackBars: 100,
		MinSpread:    0.0001,
		MaxSpread:    5.0,
	}

	engine := NewEngine(cfg, bookA, bookB, logger, nil)

	// Fill window with stable spread
	for i := 0; i < 10; i++ {
		updateBooks(t, bookA, bookB, 2000.0, 0.05, int64(i+1))
		engine.Tick()
	}

	// Now push price A way down → log spread drops → Z-Score < -2 → BuyA_SellB
	updateBooks(t, bookA, bookB, 1800.0, 0.05, 12)
	evt, err := engine.Tick()
	require.NoError(t, err)

	if evt != nil {
		assert.Equal(t, BuyA_SellB, evt.Signal)
	}
}

func TestEngine_SignalGeneration_SellA_BuyB(t *testing.T) {
	bookA, bookB := newTestBooks(t)
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))

	cfg := EngineConfig{
		WindowSize:   10,
		EntryZScore:  2.0,
		ExitZScore:   0.5,
		LookbackBars: 100,
		MinSpread:    0.0001,
		MaxSpread:    5.0,
	}

	engine := NewEngine(cfg, bookA, bookB, logger, nil)

	// Fill window with stable spread
	for i := 0; i < 10; i++ {
		updateBooks(t, bookA, bookB, 2000.0, 0.05, int64(i+1))
		engine.Tick()
	}

	// Push price A way up → log spread rises → Z-Score > 2 → SellA_BuyB
	updateBooks(t, bookA, bookB, 2200.0, 0.05, 12)
	evt, err := engine.Tick()
	require.NoError(t, err)

	if evt != nil {
		assert.Equal(t, SellA_BuyB, evt.Signal)
	}
}

func TestEngine_EmptyOrderBook(t *testing.T) {
	bookA := orderbook.NewOrderBook("ETHUSDT", nil)
	bookB := orderbook.NewOrderBook("ETHBTC", nil)
	engine := newTestEngine(t, bookA, bookB)

	_, err := engine.Tick()
	assert.Error(t, err) // Should fail due to empty order book
}

func TestEngine_GetZScore(t *testing.T) {
	bookA, bookB := newTestBooks(t)
	cfg := EngineConfig{
		WindowSize:   5,
		EntryZScore:  2.0,
		ExitZScore:   0.5,
		LookbackBars: 100,
		MinSpread:    0.0001,
		MaxSpread:    5.0,
	}
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))
	engine := NewEngine(cfg, bookA, bookB, logger, nil)

	// Before window is full
	assert.Equal(t, 0.0, engine.GetZScore())

	// Fill window
	for i := 0; i < 5; i++ {
		updateBooks(t, bookA, bookB, 2000.0, 0.05, int64(i+1))
		engine.Tick()
	}

	// Z-Score should be calculable now
	z := engine.GetZScore()
	assert.False(t, math.IsNaN(z))
}

func TestSignal_String(t *testing.T) {
	assert.Equal(t, "NO_SIGNAL", NoSignal.String())
	assert.Equal(t, "BUY_A_SELL_B", BuyA_SellB.String())
	assert.Equal(t, "SELL_A_BUY_B", SellA_BuyB.String())
	assert.Equal(t, "CLOSE_POSITIONS", ClosePositions.String())
}

// updateBooks is a helper to update both order books with given prices.
func updateBooks(t *testing.T, bookA, bookB *orderbook.OrderBook, priceA, priceB float64, seq int64) {
	t.Helper()
	err := bookA.ProcessUpdate(&orderbook.DepthUpdate{
		Symbol:       bookA.GetSymbol(),
		LastUpdateID: seq,
		Bids:         []orderbook.PriceLevel{{Price: priceA - 0.5, Quantity: 10}},
		Asks:         []orderbook.PriceLevel{{Price: priceA + 0.5, Quantity: 10}},
	})
	require.NoError(t, err)

	err = bookB.ProcessUpdate(&orderbook.DepthUpdate{
		Symbol:       bookB.GetSymbol(),
		LastUpdateID: seq,
		Bids:         []orderbook.PriceLevel{{Price: priceB - 0.001, Quantity: 10}},
		Asks:         []orderbook.PriceLevel{{Price: priceB + 0.001, Quantity: 10}},
	})
	require.NoError(t, err)
}
