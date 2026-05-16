// Package metrics provides a Prometheus metrics server for the trading bot.
package metrics

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// Server exposes a Prometheus metrics endpoint.
type Server struct {
	registry *prometheus.Registry
	server   *http.Server
	logger   *slog.Logger
}

// NewServer creates a metrics server on the specified port.
func NewServer(port int, path string, logger *slog.Logger) *Server {
	reg := prometheus.NewRegistry()

	// Register default Go runtime metrics
	reg.MustRegister(
		collectors.NewGoCollector(),
		collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
	)

	// Custom application info metric
	buildInfo := prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "trader_build_info",
		Help: "Build information for the trading bot",
	}, []string{"version", "go_version"})
	reg.MustRegister(buildInfo)
	buildInfo.WithLabelValues("2.0.0", "1.22").Set(1)

	// Uptime metric
	startTime := prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "trader_start_time_seconds",
		Help: "Start time of the trading bot in Unix seconds",
	})
	reg.MustRegister(startTime)
	startTime.Set(float64(time.Now().Unix()))

	mux := http.NewServeMux()
	mux.Handle(path, promhttp.HandlerFor(reg, promhttp.HandlerOpts{
		EnableOpenMetrics: true,
	}))
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		fmt.Fprint(w, "ok")
	})

	return &Server{
		registry: reg,
		server: &http.Server{
			Addr:         fmt.Sprintf(":%d", port),
			Handler:      mux,
			ReadTimeout:  5 * time.Second,
			WriteTimeout: 10 * time.Second,
		},
		logger: logger,
	}
}

// Registry returns the Prometheus registry for registering custom metrics.
func (s *Server) Registry() *prometheus.Registry {
	return s.registry
}

// Start begins serving metrics.
func (s *Server) Start() error {
	s.logger.Info("metrics server starting", "addr", s.server.Addr)
	go func() {
		if err := s.server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			s.logger.Error("metrics server error", "error", err)
		}
	}()
	return nil
}

// Shutdown gracefully stops the metrics server.
func (s *Server) Shutdown(ctx context.Context) error {
	return s.server.Shutdown(ctx)
}
