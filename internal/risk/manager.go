// Package risk implements the Risk Manager with a mandatory kill switch
// based on real-time drawdown monitoring.
package risk

import (
	"fmt"
	"log/slog"
	"math"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

// ══════════════════════════════════════════════════════════════════════
//                          CONFIG
// ══════════════════════════════════════════════════════════════════════

// ManagerConfig holds risk management parameters.
type ManagerConfig struct {
	MaxDrawdownPct   float64       // Maximum allowed drawdown percentage (e.g., 5.0 for 5%)
	MaxPositionUSD   float64       // Maximum position size in USD
	MaxDailyLossUSD  float64       // Maximum daily loss in USD
	CooldownPeriod   time.Duration // Cooldown after kill switch triggers
	MaxOpenPositions int           // Maximum number of simultaneous open positions
}

// DefaultManagerConfig returns production defaults.
func DefaultManagerConfig() ManagerConfig {
	return ManagerConfig{
		MaxDrawdownPct:   5.0,
		MaxPositionUSD:   10_000.0,
		MaxDailyLossUSD:  500.0,
		CooldownPeriod:   30 * time.Second,
		MaxOpenPositions: 3,
	}
}

// ══════════════════════════════════════════════════════════════════════
//                         POSITION
// ══════════════════════════════════════════════════════════════════════

// Position represents an open trading position.
type Position struct {
	ID        string    `json:"id"`
	Symbol    string    `json:"symbol"`
	Side      string    `json:"side"` // "long" or "short"
	Size      float64   `json:"size"`
	EntryPx   float64   `json:"entry_price"`
	CurrentPx float64   `json:"current_price"`
	PnL       float64   `json:"pnl"`
	OpenedAt  time.Time `json:"opened_at"`
}

// ══════════════════════════════════════════════════════════════════════
//                        RISK MANAGER
// ══════════════════════════════════════════════════════════════════════

// Manager monitors risk metrics and enforces the kill switch.
type Manager struct {
	mu              sync.RWMutex
	cfg             ManagerConfig
	logger          *slog.Logger

	// Portfolio state
	initialEquity   float64
	currentEquity   float64
	peakEquity      float64
	dailyPnL        float64
	dailyResetTime  time.Time
	positions       map[string]*Position

	// Kill switch
	killed         bool
	killedAt       time.Time
	killReason     string

	// Metrics
	equityGauge     prometheus.Gauge
	drawdownGauge   prometheus.Gauge
	dailyPnLGauge   prometheus.Gauge
	positionsGauge  prometheus.Gauge
	killSwitchGauge prometheus.Gauge
}

// NewManager creates a new risk manager.
func NewManager(cfg ManagerConfig, initialEquity float64, logger *slog.Logger, reg prometheus.Registerer) *Manager {
	m := &Manager{
		cfg:            cfg,
		logger:         logger,
		initialEquity:  initialEquity,
		currentEquity:  initialEquity,
		peakEquity:     initialEquity,
		dailyResetTime: startOfDay(time.Now()),
		positions:      make(map[string]*Position),
	}

	if reg != nil {
		m.equityGauge = prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "risk_equity_usd",
			Help: "Current portfolio equity in USD",
		})
		m.drawdownGauge = prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "risk_drawdown_pct",
			Help: "Current drawdown percentage from peak",
		})
		m.dailyPnLGauge = prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "risk_daily_pnl_usd",
			Help: "Daily PnL in USD",
		})
		m.positionsGauge = prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "risk_open_positions",
			Help: "Number of open positions",
		})
		m.killSwitchGauge = prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "risk_kill_switch_active",
			Help: "Whether the kill switch is active (1=yes, 0=no)",
		})
		reg.MustRegister(m.equityGauge, m.drawdownGauge, m.dailyPnLGauge, m.positionsGauge, m.killSwitchGauge)

		m.equityGauge.Set(initialEquity)
		m.killSwitchGauge.Set(0)
	}

	return m
}

// CanTrade checks if trading is allowed. Returns an error describing the reason if not.
func (m *Manager) CanTrade(positionSizeUSD float64) error {
	m.mu.RLock()
	defer m.mu.RUnlock()

	// Check kill switch
	if m.killed {
		if time.Since(m.killedAt) < m.cfg.CooldownPeriod {
			return fmt.Errorf("kill switch active: %s (cooldown %v remaining)",
				m.killReason, m.cfg.CooldownPeriod-time.Since(m.killedAt))
		}
		// Cooldown expired — we don't auto-reset, operator must acknowledge
		return fmt.Errorf("kill switch active: %s (requires manual reset)", m.killReason)
	}

	// Check drawdown
	drawdown := m.currentDrawdownPct()
	if drawdown >= m.cfg.MaxDrawdownPct {
		return fmt.Errorf("max drawdown exceeded: %.2f%% >= %.2f%%", drawdown, m.cfg.MaxDrawdownPct)
	}

	// Check daily loss
	if m.dailyPnL <= -m.cfg.MaxDailyLossUSD {
		return fmt.Errorf("max daily loss exceeded: $%.2f", m.dailyPnL)
	}

	// Check position size
	if positionSizeUSD > m.cfg.MaxPositionUSD {
		return fmt.Errorf("position size $%.2f exceeds max $%.2f", positionSizeUSD, m.cfg.MaxPositionUSD)
	}

	// Check open positions
	if len(m.positions) >= m.cfg.MaxOpenPositions {
		return fmt.Errorf("max open positions reached: %d", m.cfg.MaxOpenPositions)
	}

	return nil
}

// UpdateEquity updates the current portfolio equity and checks drawdown.
func (m *Manager) UpdateEquity(newEquity float64) {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.currentEquity = newEquity

	// Update peak
	if newEquity > m.peakEquity {
		m.peakEquity = newEquity
	}

	// Update daily PnL
	m.resetDailyIfNeeded()
	m.dailyPnL = newEquity - m.initialEquity

	// Check kill switch triggers
	drawdown := m.currentDrawdownPct()

	if drawdown >= m.cfg.MaxDrawdownPct {
		m.triggerKillSwitch(fmt.Sprintf("drawdown %.2f%% exceeded max %.2f%%", drawdown, m.cfg.MaxDrawdownPct))
	}

	if m.dailyPnL <= -m.cfg.MaxDailyLossUSD {
		m.triggerKillSwitch(fmt.Sprintf("daily loss $%.2f exceeded max $%.2f", math.Abs(m.dailyPnL), m.cfg.MaxDailyLossUSD))
	}

	// Update metrics
	if m.equityGauge != nil {
		m.equityGauge.Set(newEquity)
		m.drawdownGauge.Set(drawdown)
		m.dailyPnLGauge.Set(m.dailyPnL)
	}
}

// OpenPosition registers a new position.
func (m *Manager) OpenPosition(pos *Position) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if len(m.positions) >= m.cfg.MaxOpenPositions {
		return fmt.Errorf("cannot open position: max open positions reached (%d)", m.cfg.MaxOpenPositions)
	}

	m.positions[pos.ID] = pos

	if m.positionsGauge != nil {
		m.positionsGauge.Set(float64(len(m.positions)))
	}

	m.logger.Info("position opened",
		"id", pos.ID,
		"symbol", pos.Symbol,
		"side", pos.Side,
		"size", pos.Size,
		"entry_price", pos.EntryPx,
	)

	return nil
}

// ClosePosition removes a position and records its PnL.
func (m *Manager) ClosePosition(posID string, exitPx float64) (*Position, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	pos, ok := m.positions[posID]
	if !ok {
		return nil, fmt.Errorf("position not found: %s", posID)
	}

	// Calculate PnL
	pos.CurrentPx = exitPx
	if pos.Side == "long" {
		pos.PnL = (exitPx - pos.EntryPx) * pos.Size
	} else {
		pos.PnL = (pos.EntryPx - exitPx) * pos.Size
	}

	delete(m.positions, posID)

	if m.positionsGauge != nil {
		m.positionsGauge.Set(float64(len(m.positions)))
	}

	m.logger.Info("position closed",
		"id", pos.ID,
		"symbol", pos.Symbol,
		"pnl", pos.PnL,
		"exit_price", exitPx,
	)

	return pos, nil
}

// IsKilled returns whether the kill switch is active.
func (m *Manager) IsKilled() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.killed
}

// ResetKillSwitch manually resets the kill switch (operator action).
func (m *Manager) ResetKillSwitch() {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.killed = false
	m.killReason = ""

	if m.killSwitchGauge != nil {
		m.killSwitchGauge.Set(0)
	}

	m.logger.Warn("kill switch manually reset")
}

// GetDrawdownPct returns the current drawdown percentage.
func (m *Manager) GetDrawdownPct() float64 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.currentDrawdownPct()
}

// GetPositions returns a snapshot of all open positions.
func (m *Manager) GetPositions() []*Position {
	m.mu.RLock()
	defer m.mu.RUnlock()

	result := make([]*Position, 0, len(m.positions))
	for _, p := range m.positions {
		cp := *p // Copy
		result = append(result, &cp)
	}
	return result
}

// ── Internal helpers ──

func (m *Manager) currentDrawdownPct() float64 {
	if m.peakEquity <= 0 {
		return 0
	}
	return ((m.peakEquity - m.currentEquity) / m.peakEquity) * 100.0
}

func (m *Manager) triggerKillSwitch(reason string) {
	if m.killed {
		return // Already triggered
	}

	m.killed = true
	m.killedAt = time.Now()
	m.killReason = reason

	if m.killSwitchGauge != nil {
		m.killSwitchGauge.Set(1)
	}

	m.logger.Error("⚠️ KILL SWITCH TRIGGERED",
		"reason", reason,
		"equity", m.currentEquity,
		"peak", m.peakEquity,
		"drawdown_pct", m.currentDrawdownPct(),
	)
}

func (m *Manager) resetDailyIfNeeded() {
	now := time.Now()
	today := startOfDay(now)
	if today.After(m.dailyResetTime) {
		m.dailyPnL = 0
		m.dailyResetTime = today
	}
}

func startOfDay(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location())
}
