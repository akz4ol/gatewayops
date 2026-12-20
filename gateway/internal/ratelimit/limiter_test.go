package ratelimit

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/akz4ol/gatewayops/gateway/internal/database"
	"github.com/redis/go-redis/v9"
	"github.com/rs/zerolog"
)

// Use a private Unix socket so tests cannot affect a developer's Redis data.
func testLimiter(t *testing.T) *Limiter {
	t.Helper()
	bin, err := exec.LookPath("redis-server")
	if err != nil {
		t.Skip("install redis-server to run Redis integration tests")
	}
	dir, err := os.MkdirTemp("", "gwo-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	socket := filepath.Join(dir, "r.sock")
	cmd := exec.Command(bin, "--port", "0", "--unixsocket", socket, "--save", "", "--appendonly", "no")
	cmd.Dir = dir
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cmd.Process.Kill(); cmd.Wait() })
	client := redis.NewClient(&redis.Options{Network: "unix", Addr: socket, MaxRetries: -1})
	t.Cleanup(func() { client.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	for client.Ping(ctx).Err() != nil {
		if ctx.Err() != nil {
			t.Fatal("Redis did not start on", socket)
		}
		time.Sleep(10 * time.Millisecond)
	}
	return NewLimiter(&database.Redis{Client: client}, zerolog.Nop())
}

func TestDeniedRequestsDoNotConsumeCapacity(t *testing.T) {
	l := testLimiter(t)
	ctx := context.Background()
	for i := 0; i < 5; i++ {
		ok, left, reset, err := l.Allow(ctx, "key", 2)
		if err != nil || ok != (i < 2) || left != max(1-i, 0) || reset < 1 || reset > 60 {
			t.Fatalf("request %d: %v %d %d %v", i, ok, left, reset, err)
		}
	}
	if n, err := l.GetUsage(ctx, "key"); err != nil || n != 2 {
		t.Fatalf("usage=%d, want 2; error %v", n, err)
	}
}

// Substitute only the clock, keeping the exact production Lua and a real Redis.
func TestRollingBoundary(t *testing.T) {
	l := testLimiter(t)
	ctx := context.Background()
	script := redis.NewScript("local now = tonumber(ARGV[4])\n" + windowScript)
	base := int64(1780000000000000)
	for i, tc := range []struct {
		offset                    int64
		limit, allow, left, reset int64
	}{
		{0, 2, 1, 1, 60},
		{10000000, 2, 1, 0, 50},
		{59999999, 2, 0, 0, 1},
		{60000000, 2, 1, 0, 10},
		{60000000, 2, 0, 0, 10},
		{60000001, 2, 0, 0, 10},
		{69999999, 2, 0, 0, 1},
		{70000000, 2, 1, 0, 50},
		{70000001, 1, 0, 0, 60}, // lowering quota requires both entries to expire
		{130000000, 2, 1, 1, 60},
		{130000000, 2, 1, 0, 60}, // same timestamp, different members
		{130000000, 2, 0, 0, 60},
	} {
		got, err := script.Run(ctx, l.redis.Client, []string{"window"}, time.Minute.Microseconds(), tc.limit, i, base+tc.offset).Int64Slice()
		want := []int64{tc.allow, tc.left, tc.reset}
		if err != nil || !slices.Equal(got, want) {
			t.Fatalf("step %d at %d us: got %v, %v; want %v", i, tc.offset, got, err, want)
		}
	}
}

func TestConcurrentAdmissions(t *testing.T) {
	l := testLimiter(t)
	ctx := context.Background()
	const limit = 7
	start := make(chan struct{})
	results := make(chan bool, 100)
	for range cap(results) {
		go func() {
			<-start
			ok, _, _, err := l.Allow(ctx, "shared", limit)
			if err != nil {
				t.Error(err)
			}
			results <- ok
		}()
	}
	close(start)
	n := 0
	for range cap(results) {
		if <-results {
			n++
		}
	}
	if n != limit {
		t.Fatalf("admitted %d, want %d", n, limit)
	}
	ttl, err := l.redis.Client.PTTL(ctx, windowKey("shared")).Result()
	if err != nil || ttl <= 0 || ttl > time.Minute+time.Millisecond {
		t.Fatalf("unexpected TTL %v, %v", ttl, err)
	}
}

func TestUsageResetAndBurst(t *testing.T) {
	l := testLimiter(t)
	ctx := context.Background()
	for i := 0; i < 4; i++ {
		ok, _, _, err := l.AllowWithBurst(ctx, "a", 2, 1)
		if err != nil || ok != (i < 3) {
			t.Fatalf("request %d: %v %v", i, ok, err)
		}
	}
	if ok, _, _, err := l.Allow(ctx, "b", 1); !ok || err != nil {
		t.Fatalf("other key: %v %v", ok, err)
	}
	if err := l.Reset(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]int{"a": 0, "b": 1} {
		if got, err := l.GetUsage(ctx, key); err != nil || got != want {
			t.Errorf("%s usage %d, %v; want %d", key, got, err, want)
		}
	}
	if err := l.redis.Client.ZAdd(ctx, windowKey("a"), redis.Z{Score: 1, Member: "expired"}).Err(); err != nil {
		t.Fatal(err)
	}
	if got, err := l.GetUsage(ctx, "a"); err != nil || got != 0 {
		t.Fatalf("expired usage %d, %v", got, err)
	}
}
