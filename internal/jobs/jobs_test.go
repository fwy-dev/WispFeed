package jobs_test

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/fwy-dev/WispFeed/internal/jobs"
	"github.com/fwy-dev/WispFeed/internal/platform/testdb"
	"gorm.io/gorm"
)

// 八个并发工作进程处理两百个任务，每项只能执行一次
func TestEveryJobRunsOnce(t *testing.T) {
	db := testdb.New(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	const n = 200
	for i := range n {
		if err := jobs.Enqueue(ctx, db, "count", i); err != nil {
			t.Fatal(err)
		}
	}

	var mu sync.Mutex
	ran, left := make([]int, n), n
	w := jobs.NewWorker(db)
	w.Handle("count", func(ctx context.Context, payload []byte) error {
		var i int
		if err := json.Unmarshal(payload, &i); err != nil {
			return err
		}
		mu.Lock()
		defer mu.Unlock()
		ran[i]++
		if left--; left == 0 {
			cancel()
		}
		return nil
	})

	w.Run(ctx, 8, time.Millisecond, time.Minute, time.Minute)
	for i, times := range ran {
		if times != 1 {
			t.Errorf("job %d ran %d times, want 1", i, times)
		}
	}
}

// 事务回滚时入队也应撤销
func TestEnqueueRollsBack(t *testing.T) {
	db := testdb.New(t)
	ctx := context.Background()
	w := jobs.NewWorker(db)

	cancelWrite := errors.New("cancel write")
	err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := jobs.Enqueue(ctx, tx, "count", 1); err != nil {
			return err
		}
		return cancelWrite
	})
	if !errors.Is(err, cancelWrite) {
		t.Fatalf("expected rollback, got %v", err)
	}
	if ok, err := w.RunOne(ctx); ok || err != nil {
		t.Fatalf("after a rollback: ran = %v, err = %v, want no job", ok, err)
	}
}
