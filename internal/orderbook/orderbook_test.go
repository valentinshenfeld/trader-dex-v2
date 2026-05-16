package orderbook

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewOrderBook(t *testing.T) {
	ob := NewOrderBook("BTCUSDT", nil)
	assert.NotNil(t, ob)
	assert.Equal(t, "BTCUSDT", ob.GetSymbol())
}

func TestProcessUpdate_BasicBidsAsks(t *testing.T) {
	ob := NewOrderBook("ETHUSDT", nil)

	update := &DepthUpdate{
		Symbol:       "ETHUSDT",
		LastUpdateID: 1,
		Bids: []PriceLevel{
			{Price: 2000.0, Quantity: 5.0},
			{Price: 1999.0, Quantity: 10.0},
			{Price: 1998.0, Quantity: 15.0},
		},
		Asks: []PriceLevel{
			{Price: 2001.0, Quantity: 3.0},
			{Price: 2002.0, Quantity: 8.0},
			{Price: 2003.0, Quantity: 12.0},
		},
	}

	err := ob.ProcessUpdate(update)
	require.NoError(t, err)

	quote, err := ob.GetBestQuote()
	require.NoError(t, err)

	assert.Equal(t, 2000.0, quote.BidPrice)
	assert.Equal(t, 5.0, quote.BidQty)
	assert.Equal(t, 2001.0, quote.AskPrice)
	assert.Equal(t, 3.0, quote.AskQty)
	assert.InDelta(t, 2000.5, quote.MidPrice, 0.01)
	assert.InDelta(t, 1.0, quote.Spread, 0.01)
}

func TestProcessUpdate_RemoveLevel(t *testing.T) {
	ob := NewOrderBook("ETHUSDT", nil)

	// Initial state
	err := ob.ProcessUpdate(&DepthUpdate{
		Symbol:       "ETHUSDT",
		LastUpdateID: 1,
		Bids: []PriceLevel{
			{Price: 2000.0, Quantity: 5.0},
			{Price: 1999.0, Quantity: 10.0},
		},
		Asks: []PriceLevel{
			{Price: 2001.0, Quantity: 3.0},
		},
	})
	require.NoError(t, err)

	// Remove top bid (quantity = 0)
	err = ob.ProcessUpdate(&DepthUpdate{
		Symbol:       "ETHUSDT",
		LastUpdateID: 2,
		Bids: []PriceLevel{
			{Price: 2000.0, Quantity: 0},
		},
		Asks: []PriceLevel{},
	})
	require.NoError(t, err)

	quote, err := ob.GetBestQuote()
	require.NoError(t, err)
	assert.Equal(t, 1999.0, quote.BidPrice)
}

func TestProcessUpdate_UpdateExistingLevel(t *testing.T) {
	ob := NewOrderBook("ETHUSDT", nil)

	err := ob.ProcessUpdate(&DepthUpdate{
		Symbol:       "ETHUSDT",
		LastUpdateID: 1,
		Bids: []PriceLevel{
			{Price: 2000.0, Quantity: 5.0},
		},
		Asks: []PriceLevel{
			{Price: 2001.0, Quantity: 3.0},
		},
	})
	require.NoError(t, err)

	// Update bid quantity
	err = ob.ProcessUpdate(&DepthUpdate{
		Symbol:       "ETHUSDT",
		LastUpdateID: 2,
		Bids: []PriceLevel{
			{Price: 2000.0, Quantity: 20.0},
		},
		Asks: []PriceLevel{},
	})
	require.NoError(t, err)

	quote, err := ob.GetBestQuote()
	require.NoError(t, err)
	assert.Equal(t, 20.0, quote.BidQty)
}

func TestProcessUpdate_StaleUpdate(t *testing.T) {
	ob := NewOrderBook("ETHUSDT", nil)

	err := ob.ProcessUpdate(&DepthUpdate{
		Symbol:       "ETHUSDT",
		LastUpdateID: 10,
		Bids: []PriceLevel{
			{Price: 2000.0, Quantity: 5.0},
		},
		Asks: []PriceLevel{
			{Price: 2001.0, Quantity: 3.0},
		},
	})
	require.NoError(t, err)

	// Stale update should be skipped
	err = ob.ProcessUpdate(&DepthUpdate{
		Symbol:       "ETHUSDT",
		LastUpdateID: 5,
		Bids: []PriceLevel{
			{Price: 2000.0, Quantity: 99.0},
		},
		Asks: []PriceLevel{},
	})
	require.NoError(t, err)

	quote, err := ob.GetBestQuote()
	require.NoError(t, err)
	assert.Equal(t, 5.0, quote.BidQty) // Not updated to 99
}

func TestGetBestQuote_EmptyBook(t *testing.T) {
	ob := NewOrderBook("ETHUSDT", nil)
	_, err := ob.GetBestQuote()
	assert.Error(t, err)
}

func TestGetMidPrice(t *testing.T) {
	ob := NewOrderBook("ETHUSDT", nil)

	err := ob.ProcessUpdate(&DepthUpdate{
		Symbol:       "ETHUSDT",
		LastUpdateID: 1,
		Bids: []PriceLevel{
			{Price: 100.0, Quantity: 1.0},
		},
		Asks: []PriceLevel{
			{Price: 102.0, Quantity: 1.0},
		},
	})
	require.NoError(t, err)

	mid, err := ob.GetMidPrice()
	require.NoError(t, err)
	assert.InDelta(t, 101.0, mid, 0.001)
}

func TestSnapshot(t *testing.T) {
	ob := NewOrderBook("ETHUSDT", nil)

	err := ob.ProcessUpdate(&DepthUpdate{
		Symbol:       "ETHUSDT",
		LastUpdateID: 1,
		Bids: []PriceLevel{
			{Price: 2000.0, Quantity: 5.0},
			{Price: 1999.0, Quantity: 10.0},
			{Price: 1998.0, Quantity: 15.0},
		},
		Asks: []PriceLevel{
			{Price: 2001.0, Quantity: 3.0},
			{Price: 2002.0, Quantity: 8.0},
		},
	})
	require.NoError(t, err)

	bids, asks := ob.Snapshot(2)
	assert.Len(t, bids, 2)
	assert.Len(t, asks, 2)
	assert.Equal(t, 2000.0, bids[0].Price)
	assert.Equal(t, 2001.0, asks[0].Price)
}

func TestConcurrentAccess(t *testing.T) {
	ob := NewOrderBook("ETHUSDT", nil)

	// Seed initial data
	err := ob.ProcessUpdate(&DepthUpdate{
		Symbol:       "ETHUSDT",
		LastUpdateID: 1,
		Bids:         []PriceLevel{{Price: 100, Quantity: 1}},
		Asks:         []PriceLevel{{Price: 101, Quantity: 1}},
	})
	require.NoError(t, err)

	done := make(chan struct{})

	// Writer goroutine
	go func() {
		defer close(done)
		for i := int64(2); i < 1000; i++ {
			_ = ob.ProcessUpdate(&DepthUpdate{
				Symbol:       "ETHUSDT",
				LastUpdateID: i,
				Bids:         []PriceLevel{{Price: 100, Quantity: float64(i)}},
				Asks:         []PriceLevel{},
			})
			time.Sleep(time.Microsecond)
		}
	}()

	// Reader goroutine
	for i := 0; i < 100; i++ {
		_, _ = ob.GetBestQuote()
		time.Sleep(10 * time.Microsecond)
	}

	<-done
}

func TestApplyLevel_InsertMiddle(t *testing.T) {
	ob := NewOrderBook("TEST", nil)

	err := ob.ProcessUpdate(&DepthUpdate{
		Symbol:       "TEST",
		LastUpdateID: 1,
		Bids: []PriceLevel{
			{Price: 100.0, Quantity: 1.0},
			{Price: 98.0, Quantity: 1.0},
		},
		Asks: []PriceLevel{
			{Price: 101.0, Quantity: 1.0},
		},
	})
	require.NoError(t, err)

	// Insert level at 99 in the middle
	err = ob.ProcessUpdate(&DepthUpdate{
		Symbol:       "TEST",
		LastUpdateID: 2,
		Bids: []PriceLevel{
			{Price: 99.0, Quantity: 5.0},
		},
		Asks: []PriceLevel{},
	})
	require.NoError(t, err)

	bids, _ := ob.Snapshot(10)
	assert.Len(t, bids, 3)
	assert.Equal(t, 100.0, bids[0].Price)
	assert.Equal(t, 99.0, bids[1].Price)
	assert.Equal(t, 98.0, bids[2].Price)
}
