// Package orderbook implements a high-performance L2 order book with WebSocket
// connectivity and an async worker pool for processing market data updates.
package orderbook

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"sort"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/prometheus/client_golang/prometheus"
)

// ══════════════════════════════════════════════════════════════════════
//                          ORDER BOOK
// ══════════════════════════════════════════════════════════════════════

// PriceLevel represents a single price level in the order book.
type PriceLevel struct {
	Price    float64 `json:"price"`
	Quantity float64 `json:"quantity"`
}

// Quote represents the best bid/ask from the order book.
type Quote struct {
	BidPrice float64
	BidQty   float64
	AskPrice float64
	AskQty   float64
	Spread   float64
	MidPrice float64
	Timestamp time.Time
}

// OrderBook maintains a local L2 order book with thread-safe access.
type OrderBook struct {
	mu       sync.RWMutex
	symbol   string
	bids     []PriceLevel // sorted descending by price
	asks     []PriceLevel // sorted ascending by price
	lastSeq  int64
	lastUpdate time.Time

	// Metrics
	updateCount   prometheus.Counter
	latencyHist   prometheus.Histogram
	spreadGauge   prometheus.Gauge
	depthGaugeBid prometheus.Gauge
	depthGaugeAsk prometheus.Gauge
}

// NewOrderBook creates a new L2 order book for the given symbol.
func NewOrderBook(symbol string, reg prometheus.Registerer) *OrderBook {
	ob := &OrderBook{
		symbol: symbol,
		bids:   make([]PriceLevel, 0, 500),
		asks:   make([]PriceLevel, 0, 500),
	}

	if reg != nil {
		ob.updateCount = prometheus.NewCounter(prometheus.CounterOpts{
			Name:        "orderbook_updates_total",
			Help:        "Total number of order book updates processed",
			ConstLabels: prometheus.Labels{"symbol": symbol},
		})
		ob.latencyHist = prometheus.NewHistogram(prometheus.HistogramOpts{
			Name:        "orderbook_update_latency_microseconds",
			Help:        "Latency of order book updates in microseconds",
			ConstLabels: prometheus.Labels{"symbol": symbol},
			Buckets:     []float64{10, 50, 100, 250, 500, 1000, 5000},
		})
		ob.spreadGauge = prometheus.NewGauge(prometheus.GaugeOpts{
			Name:        "orderbook_spread_bps",
			Help:        "Current order book spread in basis points",
			ConstLabels: prometheus.Labels{"symbol": symbol},
		})
		ob.depthGaugeBid = prometheus.NewGauge(prometheus.GaugeOpts{
			Name:        "orderbook_bid_depth",
			Help:        "Number of bid levels in the order book",
			ConstLabels: prometheus.Labels{"symbol": symbol},
		})
		ob.depthGaugeAsk = prometheus.NewGauge(prometheus.GaugeOpts{
			Name:        "orderbook_ask_depth",
			Help:        "Number of ask levels in the order book",
			ConstLabels: prometheus.Labels{"symbol": symbol},
		})
		reg.MustRegister(ob.updateCount, ob.latencyHist, ob.spreadGauge, ob.depthGaugeBid, ob.depthGaugeAsk)
	}

	return ob
}

// ProcessUpdate applies an incremental depth update to the order book.
// Zero-quantity levels are removed. Thread-safe via RWMutex.
func (ob *OrderBook) ProcessUpdate(update *DepthUpdate) error {
	start := time.Now()
	ob.mu.Lock()
	defer ob.mu.Unlock()

	// Sequence validation
	if update.LastUpdateID <= ob.lastSeq {
		return nil // Skip stale updates
	}

	// Apply bid updates (descending sort)
	for _, level := range update.Bids {
		ob.bids = applyLevel(ob.bids, level, true)
	}

	// Apply ask updates (ascending sort)
	for _, level := range update.Asks {
		ob.asks = applyLevel(ob.asks, level, false)
	}

	ob.lastSeq = update.LastUpdateID
	ob.lastUpdate = time.Now()

	// Update metrics
	elapsed := float64(time.Since(start).Microseconds())
	if ob.updateCount != nil {
		ob.updateCount.Inc()
		ob.latencyHist.Observe(elapsed)
		ob.depthGaugeBid.Set(float64(len(ob.bids)))
		ob.depthGaugeAsk.Set(float64(len(ob.asks)))

		if len(ob.bids) > 0 && len(ob.asks) > 0 {
			mid := (ob.bids[0].Price + ob.asks[0].Price) / 2
			if mid > 0 {
				spreadBps := ((ob.asks[0].Price - ob.bids[0].Price) / mid) * 10_000
				ob.spreadGauge.Set(spreadBps)
			}
		}
	}

	return nil
}

// GetBestQuote returns the best bid/ask quote. Thread-safe.
func (ob *OrderBook) GetBestQuote() (*Quote, error) {
	ob.mu.RLock()
	defer ob.mu.RUnlock()

	if len(ob.bids) == 0 || len(ob.asks) == 0 {
		return nil, fmt.Errorf("order book for %s is empty", ob.symbol)
	}

	bid := ob.bids[0]
	ask := ob.asks[0]
	mid := (bid.Price + ask.Price) / 2
	spread := ask.Price - bid.Price

	return &Quote{
		BidPrice:  bid.Price,
		BidQty:    bid.Quantity,
		AskPrice:  ask.Price,
		AskQty:    ask.Quantity,
		Spread:    spread,
		MidPrice:  mid,
		Timestamp: ob.lastUpdate,
	}, nil
}

// GetMidPrice returns the mid-price of the order book.
func (ob *OrderBook) GetMidPrice() (float64, error) {
	q, err := ob.GetBestQuote()
	if err != nil {
		return 0, err
	}
	return q.MidPrice, nil
}

// GetSymbol returns the symbol of this order book.
func (ob *OrderBook) GetSymbol() string {
	return ob.symbol
}

// Snapshot returns a snapshot of the top N levels.
func (ob *OrderBook) Snapshot(depth int) (bids, asks []PriceLevel) {
	ob.mu.RLock()
	defer ob.mu.RUnlock()

	bidN := int(math.Min(float64(depth), float64(len(ob.bids))))
	askN := int(math.Min(float64(depth), float64(len(ob.asks))))

	bids = make([]PriceLevel, bidN)
	asks = make([]PriceLevel, askN)
	copy(bids, ob.bids[:bidN])
	copy(asks, ob.asks[:askN])
	return
}

// applyLevel inserts or updates a price level. Removes it if quantity is zero.
func applyLevel(levels []PriceLevel, update PriceLevel, descending bool) []PriceLevel {
	idx := sort.Search(len(levels), func(i int) bool {
		if descending {
			return levels[i].Price <= update.Price
		}
		return levels[i].Price >= update.Price
	})

	// Check if level already exists at this price
	if idx < len(levels) && levels[idx].Price == update.Price {
		if update.Quantity == 0 {
			// Remove level
			return append(levels[:idx], levels[idx+1:]...)
		}
		// Update quantity
		levels[idx].Quantity = update.Quantity
		return levels
	}

	// If zero quantity on a non-existent level, nothing to do
	if update.Quantity == 0 {
		return levels
	}

	// Insert new level
	levels = append(levels, PriceLevel{})
	copy(levels[idx+1:], levels[idx:])
	levels[idx] = update
	return levels
}

// ══════════════════════════════════════════════════════════════════════
//                       DEPTH UPDATE
// ══════════════════════════════════════════════════════════════════════

// DepthUpdate represents an incremental order book update from the exchange.
type DepthUpdate struct {
	Symbol       string       `json:"s"`
	Bids         []PriceLevel `json:"b"`
	Asks         []PriceLevel `json:"a"`
	LastUpdateID int64        `json:"u"`
	EventTime    int64        `json:"E"`
}

// ══════════════════════════════════════════════════════════════════════
//                     WEBSOCKET CONNECTOR
// ══════════════════════════════════════════════════════════════════════

// ConnectorConfig holds WebSocket connection parameters.
type ConnectorConfig struct {
	URL            string
	Symbols        []string
	WorkerPoolSize int
	ReconnectDelay time.Duration
	PingInterval   time.Duration
	MaxRetries     int
	BufferSize     int
}

// Connector manages WebSocket connections and dispatches updates to order books.
type Connector struct {
	cfg        ConnectorConfig
	books      map[string]*OrderBook
	updateCh   chan *DepthUpdate
	logger     *slog.Logger
	mu         sync.RWMutex
	connected  bool

	// Metrics
	reconnects prometheus.Counter
	msgCount   prometheus.Counter
	errCount   prometheus.Counter
}

// NewConnector creates a new WebSocket connector with an async worker pool.
func NewConnector(cfg ConnectorConfig, logger *slog.Logger, reg prometheus.Registerer) *Connector {
	if cfg.WorkerPoolSize <= 0 {
		cfg.WorkerPoolSize = 4
	}
	if cfg.BufferSize <= 0 {
		cfg.BufferSize = 4096
	}
	if cfg.MaxRetries <= 0 {
		cfg.MaxRetries = 10
	}
	if cfg.ReconnectDelay <= 0 {
		cfg.ReconnectDelay = 5 * time.Second
	}
	if cfg.PingInterval <= 0 {
		cfg.PingInterval = 30 * time.Second
	}

	c := &Connector{
		cfg:      cfg,
		books:    make(map[string]*OrderBook),
		updateCh: make(chan *DepthUpdate, cfg.BufferSize),
		logger:   logger,
	}

	// Create order books for each symbol
	for _, sym := range cfg.Symbols {
		c.books[sym] = NewOrderBook(sym, reg)
	}

	// Register connector-level metrics
	if reg != nil {
		c.reconnects = prometheus.NewCounter(prometheus.CounterOpts{
			Name: "ws_reconnects_total",
			Help: "Total WebSocket reconnection attempts",
		})
		c.msgCount = prometheus.NewCounter(prometheus.CounterOpts{
			Name: "ws_messages_total",
			Help: "Total WebSocket messages received",
		})
		c.errCount = prometheus.NewCounter(prometheus.CounterOpts{
			Name: "ws_errors_total",
			Help: "Total WebSocket errors",
		})
		reg.MustRegister(c.reconnects, c.msgCount, c.errCount)
	}

	return c
}

// GetOrderBook returns the order book for a given symbol.
func (c *Connector) GetOrderBook(symbol string) (*OrderBook, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()

	book, ok := c.books[symbol]
	if !ok {
		return nil, fmt.Errorf("order book not found for symbol: %s", symbol)
	}
	return book, nil
}

// Start begins the WebSocket connection and worker pool.
func (c *Connector) Start(ctx context.Context) error {
	// Start worker pool
	for i := 0; i < c.cfg.WorkerPoolSize; i++ {
		go c.worker(ctx, i)
	}

	// Start WebSocket connection with reconnect logic
	go c.connectLoop(ctx)

	c.logger.Info("connector started",
		"workers", c.cfg.WorkerPoolSize,
		"symbols", c.cfg.Symbols,
		"buffer_size", c.cfg.BufferSize,
	)

	return nil
}

// worker processes depth updates from the channel.
func (c *Connector) worker(ctx context.Context, id int) {
	c.logger.Debug("worker started", "id", id)
	for {
		select {
		case <-ctx.Done():
			c.logger.Debug("worker stopping", "id", id)
			return
		case update := <-c.updateCh:
			book, err := c.GetOrderBook(update.Symbol)
			if err != nil {
				c.logger.Warn("unknown symbol in update", "symbol", update.Symbol, "error", err)
				continue
			}
			if err := book.ProcessUpdate(update); err != nil {
				c.logger.Error("failed to process update", "symbol", update.Symbol, "error", err)
				if c.errCount != nil {
					c.errCount.Inc()
				}
			}
		}
	}
}

// connectLoop manages WebSocket connection with exponential backoff reconnection.
func (c *Connector) connectLoop(ctx context.Context) {
	retries := 0
	for {
		select {
		case <-ctx.Done():
			return
		default:
		}

		err := c.connect(ctx)
		if err != nil {
			if c.errCount != nil {
				c.errCount.Inc()
			}
			if c.reconnects != nil {
				c.reconnects.Inc()
			}

			retries++
			if retries > c.cfg.MaxRetries {
				c.logger.Error("max retries exceeded, stopping connector", "retries", retries)
				return
			}

			// Exponential backoff: delay * 2^(retries-1), capped at 60s
			backoff := c.cfg.ReconnectDelay * time.Duration(1<<uint(retries-1))
			if backoff > 60*time.Second {
				backoff = 60 * time.Second
			}

			c.logger.Warn("WebSocket disconnected, reconnecting",
				"error", err,
				"retry", retries,
				"backoff", backoff,
			)

			select {
			case <-ctx.Done():
				return
			case <-time.After(backoff):
			}
		} else {
			retries = 0 // Reset on successful connection
		}
	}
}

// connect establishes a WebSocket connection and reads messages.
func (c *Connector) connect(ctx context.Context) error {
	dialer := websocket.Dialer{
		HandshakeTimeout: 10 * time.Second,
	}

	conn, _, err := dialer.DialContext(ctx, c.cfg.URL, nil)
	if err != nil {
		return fmt.Errorf("failed to connect to %s: %w", c.cfg.URL, err)
	}
	defer conn.Close()

	c.mu.Lock()
	c.connected = true
	c.mu.Unlock()

	defer func() {
		c.mu.Lock()
		c.connected = false
		c.mu.Unlock()
	}()

	c.logger.Info("WebSocket connected", "url", c.cfg.URL)

	// Set up ping/pong
	conn.SetPongHandler(func(string) error {
		return conn.SetReadDeadline(time.Now().Add(c.cfg.PingInterval * 2))
	})

	// Start ping ticker
	pingDone := make(chan struct{})
	go func() {
		defer close(pingDone)
		ticker := time.NewTicker(c.cfg.PingInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if err := conn.WriteMessage(websocket.PingMessage, nil); err != nil {
					return
				}
			}
		}
	}()

	// Subscribe to depth streams
	if err := c.subscribe(conn); err != nil {
		return fmt.Errorf("subscription failed: %w", err)
	}

	// Read messages
	for {
		select {
		case <-ctx.Done():
			return nil
		default:
		}

		_ = conn.SetReadDeadline(time.Now().Add(c.cfg.PingInterval * 3))

		_, msg, err := conn.ReadMessage()
		if err != nil {
			return fmt.Errorf("read error: %w", err)
		}

		if c.msgCount != nil {
			c.msgCount.Inc()
		}

		var update DepthUpdate
		if err := json.Unmarshal(msg, &update); err != nil {
			c.logger.Debug("failed to parse message", "error", err)
			continue
		}

		if update.Symbol == "" {
			continue // Not a depth update
		}

		// Non-blocking send to the update channel
		select {
		case c.updateCh <- &update:
		default:
			c.logger.Warn("update channel full, dropping message", "symbol", update.Symbol)
		}
	}
}

// subscribe sends subscription messages for all symbols.
func (c *Connector) subscribe(conn *websocket.Conn) error {
	// Build Binance-style subscription
	streams := make([]string, len(c.cfg.Symbols))
	for i, sym := range c.cfg.Symbols {
		streams[i] = fmt.Sprintf("%s@depth@100ms", sym)
	}

	sub := map[string]interface{}{
		"method": "SUBSCRIBE",
		"params": streams,
		"id":     1,
	}

	if err := conn.WriteJSON(sub); err != nil {
		return fmt.Errorf("failed to send subscription: %w", err)
	}

	c.logger.Info("subscribed to streams", "streams", streams)
	return nil
}

// IsConnected returns whether the WebSocket is currently connected.
func (c *Connector) IsConnected() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.connected
}
