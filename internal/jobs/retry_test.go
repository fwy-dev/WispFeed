package jobs

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/fwy-dev/WispFeed/internal/platform/testdb"
	"gorm.io/gorm"
)

// 构造空队列和可控制失败次数的任务
func queue(t *testing.T) (w *Worker, db *gorm.DB, clock *time.Time, fails *bool) {
	db = testdb.New(t)
	if err := Enqueue(context.Background(), db, "flaky", 1); err != nil {
		t.Fatal(err)
	}
	clock, fails = new(time.Now()), new(true)
	w = NewWorker(db)
	w.now = func() time.Time { return *clock }
	w.Handle("flaky", func(context.Context, []byte) error {
		if *fails {
			return errors.New("not this time")
		}
		return nil
	})
	return w, db, clock, fails
}

// 失败后必须等到重试时间
func TestFailedJobWaits(t *testing.T) {
	w, _, clock, fails := queue(t)
	ctx := context.Background()

	if ok, err := w.RunOne(ctx); !ok || err == nil {
		t.Fatalf("first try: ran = %v, err = %v, want a job and an error", ok, err)
	}
	*fails = false
	if ok, _ := w.RunOne(ctx); ok {
		t.Fatal("the job was tried again at once, want a wait")
	}
	*clock = clock.Add(baseWait)
	if ok, err := w.RunOne(ctx); !ok || err != nil {
		t.Fatalf("after the wait: ran = %v, err = %v, want a job and no error", ok, err)
	}
}

// 持续失败的任务最终携带错误进入死信
func TestDeadAfterLastAttempt(t *testing.T) {
	w, db, clock, _ := queue(t)
	ctx := context.Background()

	for range MaxAttempts {
		if ok, err := w.RunOne(ctx); !ok || err == nil {
			t.Fatalf("ran = %v, err = %v, want a job and an error", ok, err)
		}
		*clock = clock.Add(maxWait)
	}
	if ok, _ := w.RunOne(ctx); ok {
		t.Fatal("a dead job was tried again")
	}
	var status, lastError string
	err := db.WithContext(ctx).Raw(`select status, last_error from jobs`).Row().Scan(&status, &lastError)
	if err != nil || status != "dead" || lastError != "not this time" {
		t.Fatalf("status = %q, last error = %q, err = %v, want a dead job", status, lastError, err)
	}
}

// 模拟进程崩溃后超时回收
func TestStuckJobIsSwept(t *testing.T) {
	w, _, clock, fails := queue(t)
	ctx := context.Background()
	*fails = false

	// 领取后不再更新任务
	if _, err := w.claim(ctx); err != nil {
		t.Fatal(err)
	}
	if n, err := w.Sweep(ctx, time.Minute); n != 0 || err != nil {
		t.Fatalf("too early: swept = %d, err = %v, want 0", n, err)
	}
	*clock = clock.Add(2 * time.Minute)
	if n, err := w.Sweep(ctx, time.Minute); n != 1 || err != nil {
		t.Fatalf("after the timeout: swept = %d, err = %v, want 1", n, err)
	}
	if ok, err := w.RunOne(ctx); !ok || err != nil {
		t.Fatalf("after the sweep: ran = %v, err = %v, want a job and no error", ok, err)
	}
}

// 每次都导致进程崩溃的任务也受重试次数限制
func TestSweptJobDies(t *testing.T) {
	w, db, clock, _ := queue(t)
	ctx := context.Background()

	for range MaxAttempts {
		if _, err := w.claim(ctx); err != nil {
			t.Fatal(err)
		}
		*clock = clock.Add(2 * time.Minute)
		if n, err := w.Sweep(ctx, time.Minute); n != 1 || err != nil {
			t.Fatalf("swept = %d, err = %v, want 1", n, err)
		}
	}
	var status string
	err := db.WithContext(ctx).Raw(`select status from jobs`).Row().Scan(&status)
	if err != nil || status != "dead" {
		t.Fatalf("status = %q, err = %v, want a dead job", status, err)
	}
}

func TestLateCompletionCannotSettleReclaimedJob(t *testing.T) {
	for _, lateErr := range []error{nil, errors.New("late failure")} {
		w, db, clock, _ := queue(t)
		ctx := t.Context()
		w.Handle("flaky", func(ctx context.Context, _ []byte) error {
			*clock = clock.Add(2 * time.Minute)
			if n, err := w.Sweep(ctx, time.Minute); err != nil || n != 1 {
				t.Fatalf("swept %d: %v", n, err)
			}
			if _, err := w.claim(ctx); err != nil {
				t.Fatal(err)
			}
			return lateErr
		})
		if _, err := w.RunOne(ctx); !errors.Is(err, lateErr) {
			t.Fatal(err)
		}
		var active int64
		if err := db.Table("jobs").Where("attempts=2 and status='running'").Count(&active).Error; err != nil || active != 1 {
			t.Fatalf("active=%d, err=%v", active, err)
		}
	}
}
