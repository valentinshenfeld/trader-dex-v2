# ══════════════════════════════════════════════════════════════
#  Trader-DEX-V2 Dockerfile
#  Multi-stage build for minimal production image
# ══════════════════════════════════════════════════════════════

# ── Stage 1: Build ──
FROM golang:1.22-alpine AS builder

RUN apk add --no-cache git ca-certificates tzdata

WORKDIR /build

# Cache dependencies
COPY go.mod go.sum ./
RUN go mod download

# Copy source
COPY . .

# Build binary with optimizations
RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build \
    -ldflags="-w -s -X main.Version=$(git describe --tags --always 2>/dev/null || echo 'dev')" \
    -trimpath \
    -o /build/trader \
    ./cmd/trader

# ── Stage 2: Production ──
FROM alpine:3.20

# Security: non-root user
RUN addgroup -S trader && adduser -S trader -G trader

# Install CA certs for HTTPS/WSS connections
RUN apk add --no-cache ca-certificates tzdata

WORKDIR /app

# Copy binary and config
COPY --from=builder /build/trader /app/trader
COPY config.example.yaml /app/config.yaml

# Set ownership
RUN chown -R trader:trader /app

# Switch to non-root user
USER trader

# Health check
HEALTHCHECK --interval=30s --timeout=3s --start-period=5s --retries=3 \
    CMD wget --no-verbose --tries=1 --spider http://localhost:9090/health || exit 1

# Expose metrics port
EXPOSE 9090

ENTRYPOINT ["/app/trader"]
CMD ["-config", "/app/config.yaml"]
