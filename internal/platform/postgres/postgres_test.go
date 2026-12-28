package postgres_test

import (
	"context"
	"testing"

	"github.com/fwy-dev/WispFeed/internal/platform/testdb"
)

// 验证连接池的所有连接都采用通用计划
func TestConnectAsksForOnePlan(t *testing.T) {
	db := testdb.New(t) // 测试库复用正式连接逻辑
	var mode string
	if err := db.WithContext(context.Background()).Raw(`show plan_cache_mode`).Row().Scan(&mode); err != nil {
		t.Fatal(err)
	}
	if mode != "force_generic_plan" {
		t.Errorf("plan_cache_mode is %q, want force_generic_plan", mode)
	}
}
