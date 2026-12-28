// apitest 复用正式路由和中间件
package apitest

import (
	"testing"

	"github.com/fwy-dev/WispFeed/internal/api"
	"github.com/fwy-dev/WispFeed/internal/auth"
	"github.com/fwy-dev/WispFeed/internal/live"
	"github.com/fwy-dev/WispFeed/internal/platform/replica"
	"github.com/fwy-dev/WispFeed/internal/platform/testdb"
	"github.com/fwy-dev/WispFeed/internal/ratelimit"
	"github.com/fwy-dev/WispFeed/internal/timeline"
	"github.com/prometheus/client_golang/prometheus"
)

// 测试从空库开始，限流额度足以覆盖并发测试
func New(t *testing.T, big int) api.Config {
	t.Helper()
	db, rdb := testdb.New(t), testdb.Redis(t)
	tokens, err := auth.NewTokens("test-only-secret-for-api-integration")
	if err != nil {
		t.Fatal(err)
	}
	return api.Config{
		Tokens: tokens,
		DB:     db, Redis: rdb,
		Timelines: timeline.New(db, rdb, big),
		Reads:     replica.New(db, nil, rdb),
		Hub:       live.NewHub(),
		PerAuth:   ratelimit.New("auth", 100, 100),
		PerIP:     ratelimit.New("ip", 10000, 10000),
		PerUser:   ratelimit.New("user", 10000, 10000),
		Registry:  prometheus.NewRegistry(),
	}
}
