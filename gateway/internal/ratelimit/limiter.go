// Package ratelimit provides rate limiting using Redis.
package ratelimit

import (
	"context"
	_ "embed"
	"time"

	"github.com/akz4ol/gatewayops/gateway/internal/database"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"github.com/rs/zerolog"
)

// Limiter implements rate limiting using Redis.
type Limiter struct {
	redis  *database.Redis
	logger zerolog.Logger
	window time.Duration
}

// NewLimiter creates a new Redis-backed rate limiter.
func NewLimiter(redis *database.Redis, logger zerolog.Logger) *Limiter {
	logger.Info().Msg("Rate limiter initialized with Redis backend")
	return &Limiter{
		redis:  redis,
		logger: logger,
		window: time.Minute,
	}
}

//go:embed window.lua
var windowScript string

// Serialize pruning, admission and expiry on Redis, using one clock for all gateways.
var slidingWindow = redis.NewScript(`
local clock = redis.call('TIME')
local now = tonumber(clock[1]) * 1000000 + tonumber(clock[2])
` + windowScript)

func windowKey(key string) string {
	// Do not interpret the legacy string counters as sorted sets.
	return "ratelimit:v2:" + key
}

// Allow returns the admission decision, remaining quota and seconds to the next release.
func (l *Limiter) Allow(ctx context.Context, key string, limit int) (bool, int, int, error) {
	if limit <= 0 {
		return false, 0, 0, nil
	}
	if l.redis == nil || l.redis.Client == nil {
		l.logger.Warn().Msg("Redis unavailable, allowing request")
		return true, limit, 60, nil
	}
	result, err := slidingWindow.Run(ctx, l.redis.Client, []string{windowKey(key)},
		l.window.Microseconds(), limit, uuid.NewString()).Int64Slice()
	if err != nil {
		// Preserve the gateway's fail-open policy during Redis outages.
		l.logger.Error().Err(err).Msg("Rate limiter unavailable, allowing request")
		return true, limit, 60, nil
	}
	return result[0] == 1, int(result[1]), int(result[2]), nil
}

// AllowWithBurst explicitly adds burst capacity to the rolling limit.
func (l *Limiter) AllowWithBurst(ctx context.Context, key string, limit, burst int) (bool, int, int, error) {
	return l.Allow(ctx, key, limit+max(0, burst))
}

// GetUsage counts unexpired admissions without consuming a slot.
func (l *Limiter) GetUsage(ctx context.Context, key string) (int, error) {
	if l.redis == nil || l.redis.Client == nil {
		return 0, nil
	}
	return slidingWindow.Run(ctx, l.redis.Client, []string{windowKey(key)}, l.window.Microseconds()).Int()
}

// Reset clears the rate limit for a key.
func (l *Limiter) Reset(ctx context.Context, key string) error {
	if l.redis == nil || l.redis.Client == nil {
		return nil
	}

	redisKey := windowKey(key)
	return l.redis.Del(ctx, redisKey)
}

// Health checks if rate limiter is healthy.
func (l *Limiter) Health() bool {
	if l.redis == nil {
		return false
	}
	return l.redis.Health()
}

// Ready checks if rate limiter is ready.
func (l *Limiter) Ready() bool {
	if l.redis == nil {
		return false
	}
	return l.redis.Ready()
}
