// Package config provides application configuration management.
// It loads configuration from YAML files and environment variables.
package config

import (
	"fmt"
	"os"
	"time"

	"gopkg.in/yaml.v3"
)

// Config represents the complete application configuration.
type Config struct {
	Exchange   ExchangeConfig   `yaml:"exchange"`
	Pairs      []PairConfig     `yaml:"pairs"`
	Alpha      AlphaConfig      `yaml:"alpha"`
	Risk       RiskConfig       `yaml:"risk"`
	Execution  ExecutionConfig  `yaml:"execution"`
	Blockchain BlockchainConfig `yaml:"blockchain"`
	Metrics    MetricsConfig    `yaml:"metrics"`
}

// ExchangeConfig holds exchange connection parameters.
type ExchangeConfig struct {
	Name           string        `yaml:"name"`
	WebSocketURL   string        `yaml:"websocket_url"`
	RESTURL        string        `yaml:"rest_url"`
	APIKey         string        `yaml:"api_key"`
	APISecret      string        `yaml:"api_secret"`
	ReconnectDelay time.Duration `yaml:"reconnect_delay"`
	PingInterval   time.Duration `yaml:"ping_interval"`
	MaxRetries     int           `yaml:"max_retries"`
}

// PairConfig defines a trading pair.
type PairConfig struct {
	Symbol   string `yaml:"symbol"`
	BaseDec  int    `yaml:"base_decimals"`
	QuoteDec int    `yaml:"quote_decimals"`
	TickSize string `yaml:"tick_size"`
	LotSize  string `yaml:"lot_size"`
}

// AlphaConfig holds strategy parameters for the alpha engine.
type AlphaConfig struct {
	WindowSize    int     `yaml:"window_size"`
	EntryZScore   float64 `yaml:"entry_z_score"`
	ExitZScore    float64 `yaml:"exit_z_score"`
	LookbackBars  int     `yaml:"lookback_bars"`
	MinSpread     float64 `yaml:"min_spread"`
	MaxSpread     float64 `yaml:"max_spread"`
	UpdateRateMs  int     `yaml:"update_rate_ms"`
}

// RiskConfig holds risk management parameters.
type RiskConfig struct {
	MaxDrawdownPct   float64       `yaml:"max_drawdown_pct"`
	MaxPositionUSD   float64       `yaml:"max_position_usd"`
	MaxDailyLossUSD  float64       `yaml:"max_daily_loss_usd"`
	CooldownPeriod   time.Duration `yaml:"cooldown_period"`
	MaxOpenPositions int           `yaml:"max_open_positions"`
}

// ExecutionConfig holds trade execution parameters.
type ExecutionConfig struct {
	MaxGasPriceGwei   uint64        `yaml:"max_gas_price_gwei"`
	GasLimitBuffer    float64       `yaml:"gas_limit_buffer"`
	ConfirmationBlks  int           `yaml:"confirmation_blocks"`
	TxTimeout         time.Duration `yaml:"tx_timeout"`
	NonceRetryDelay   time.Duration `yaml:"nonce_retry_delay"`
	MaxTxRetries      int           `yaml:"max_tx_retries"`
	UseFlashbots      bool          `yaml:"use_flashbots"`
	FlashbotsEndpoint string        `yaml:"flashbots_endpoint"`
}

// BlockchainConfig holds blockchain connection parameters.
type BlockchainConfig struct {
	RPCURL           string `yaml:"rpc_url"`
	PrivateRPCURL    string `yaml:"private_rpc_url"`
	ChainID          int64  `yaml:"chain_id"`
	VaultAddress     string `yaml:"vault_address"`
	PrivateKeyEnvVar string `yaml:"private_key_env_var"`
}

// MetricsConfig holds Prometheus metrics configuration.
type MetricsConfig struct {
	Enabled bool   `yaml:"enabled"`
	Port    int    `yaml:"port"`
	Path    string `yaml:"path"`
}

// Load reads a YAML configuration file and returns a Config struct.
func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("failed to read config file %s: %w", path, err)
	}

	// Expand environment variables in the YAML content
	expanded := os.ExpandEnv(string(data))

	cfg := &Config{}
	if err := yaml.Unmarshal([]byte(expanded), cfg); err != nil {
		return nil, fmt.Errorf("failed to parse config file %s: %w", path, err)
	}

	if err := cfg.validate(); err != nil {
		return nil, fmt.Errorf("invalid config: %w", err)
	}

	return cfg, nil
}

// validate checks the configuration for logical errors.
func (c *Config) validate() error {
	if c.Exchange.WebSocketURL == "" {
		return fmt.Errorf("exchange.websocket_url is required")
	}
	if len(c.Pairs) == 0 {
		return fmt.Errorf("at least one trading pair is required")
	}
	if c.Alpha.WindowSize <= 0 {
		return fmt.Errorf("alpha.window_size must be positive")
	}
	if c.Alpha.EntryZScore <= 0 {
		return fmt.Errorf("alpha.entry_z_score must be positive")
	}
	if c.Risk.MaxDrawdownPct <= 0 || c.Risk.MaxDrawdownPct > 100 {
		return fmt.Errorf("risk.max_drawdown_pct must be between 0 and 100")
	}
	if c.Blockchain.RPCURL == "" {
		return fmt.Errorf("blockchain.rpc_url is required")
	}
	return nil
}

// DefaultConfig returns a sensible default configuration.
func DefaultConfig() *Config {
	return &Config{
		Exchange: ExchangeConfig{
			Name:           "binance",
			ReconnectDelay: 5 * time.Second,
			PingInterval:   30 * time.Second,
			MaxRetries:     10,
		},
		Alpha: AlphaConfig{
			WindowSize:   100,
			EntryZScore:  2.0,
			ExitZScore:   0.5,
			LookbackBars: 500,
			MinSpread:    0.0001,
			MaxSpread:    0.05,
			UpdateRateMs: 100,
		},
		Risk: RiskConfig{
			MaxDrawdownPct:   5.0,
			MaxPositionUSD:   10000.0,
			MaxDailyLossUSD:  500.0,
			CooldownPeriod:   30 * time.Second,
			MaxOpenPositions: 3,
		},
		Execution: ExecutionConfig{
			MaxGasPriceGwei:   100,
			GasLimitBuffer:    1.2,
			ConfirmationBlks:  2,
			TxTimeout:         2 * time.Minute,
			NonceRetryDelay:   500 * time.Millisecond,
			MaxTxRetries:      3,
			UseFlashbots:      false,
			FlashbotsEndpoint: "https://relay.flashbots.net",
		},
		Blockchain: BlockchainConfig{
			ChainID:          1,
			PrivateKeyEnvVar: "TRADER_PRIVATE_KEY",
		},
		Metrics: MetricsConfig{
			Enabled: true,
			Port:    9090,
			Path:    "/metrics",
		},
	}
}
