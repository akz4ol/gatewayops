package ratelimit

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/akz4ol/gatewayops/gateway/internal/auth"
	"github.com/akz4ol/gatewayops/gateway/internal/config"
	"github.com/akz4ol/gatewayops/gateway/internal/domain"
	"github.com/akz4ol/gatewayops/gateway/internal/middleware"
	"github.com/google/uuid"
	"github.com/rs/zerolog"
)

type keys map[string]*domain.APIKey

func (k keys) GetByHash(_ context.Context, raw string) (*domain.APIKey, error) { return k[raw], nil }

func TestConfiguredLimitsOverHTTP(t *testing.T) {
	t.Setenv("RATE_LIMIT_DEFAULT_RPM", "2")
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	known := "gwo_prod_" + strings.Repeat("a", 64)
	demo := "gwo_dev_" + strings.Repeat("b", 32)
	other := "gwo_dev_" + strings.Repeat("c", 32)
	records := keys{known: {ID: uuid.New(), OrgID: uuid.New(), RateLimit: 1}}
	logger := zerolog.Nop()
	store := auth.NewStore(records, true)
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) })
	handler := middleware.Auth(store, logger)(middleware.RateLimit(testLimiter(t), logger, cfg.RateLimit.DefaultRPM)(next))
	check := func(raw string, limit, remaining, status int) {
		t.Helper()
		req := httptest.NewRequest("POST", "/v1/mcp/mock/tools/call", nil)
		req.Header.Set("Authorization", "Bearer "+raw)
		w := httptest.NewRecorder()
		before := time.Now().Unix()
		handler.ServeHTTP(w, req)
		after := time.Now().Unix()
		h := w.Header()
		if w.Code != status || h.Get("X-RateLimit-Limit") != strconv.Itoa(limit) || h.Get("X-RateLimit-Remaining") != strconv.Itoa(remaining) {
			t.Fatalf("got %d %v, want status %d limit %d remaining %d", w.Code, h, status, limit, remaining)
		}
		reset, err := strconv.ParseInt(h.Get("X-RateLimit-Reset"), 10, 64)
		if err != nil || reset <= before || reset > after+60 {
			t.Fatalf("bad reset %v", h)
		}
		if status == 429 {
			delay, err := strconv.ParseInt(h.Get("Retry-After"), 10, 64)
			if err != nil || delay < 1 || delay > 60 || reset-delay < before || reset-delay > after {
				t.Fatalf("bad Retry-After %v", h)
			}
		} else if h.Get("Retry-After") != "" {
			t.Fatalf("unexpected Retry-After %v", h)
		}
	}
	check(known, 1, 0, 204)
	check(known, 1, 0, 429)
	records[known].RateLimit = 2
	check(known, 2, 0, 204)
	check(known, 2, 0, 429)
	check(demo, 2, 1, 204)
	check(demo, 2, 0, 204)
	check(demo, 2, 0, 429)
	check(other, 2, 1, 204)
}

func TestInvalidKeysCannotAcquireDemoQuota(t *testing.T) {
	past := time.Now().Add(-time.Hour)
	records := keys{"gwo_revoked": {Revoked: true}, "gwo_expired": {ExpiresAt: &past}}
	for _, tc := range []struct {
		key  string
		demo bool
		want error
	}{
		{"gwo_unknown", false, auth.ErrInvalidKey},
		{"gwo_revoked", true, auth.ErrRevokedKey},
		{"gwo_expired", true, auth.ErrExpiredKey},
	} {
		_, err := auth.NewStore(records, tc.demo).ValidateAPIKey(context.Background(), tc.key)
		if err != tc.want {
			t.Errorf("got %v, want %v", err, tc.want)
		}
	}
}
