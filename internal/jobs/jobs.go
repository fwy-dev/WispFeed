// jobs 包用 PostgreSQL 持久化后台任务
package jobs

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"sync"
	"time"

	"gorm.io/gorm"
)

// 复用调用方事务，以 JSONB 存储任务参数
func Enqueue(ctx context.Context, db *gorm.DB, kind string, payload any) error {
	data, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	now := time.Now()
	return db.WithContext(ctx).Exec(`insert into jobs (kind,payload,created_at,run_at)
        values (?,?::jsonb,?,?)`, kind, string(data), now, now).Error
}

// 超过最大尝试次数后进入死信
const MaxAttempts = 5

// 等待时间从基础间隔开始翻倍，直到上限
const (
	baseWait = time.Second
	maxWait  = time.Minute
)

// 用随机抖动分散重试时间
func backoff(attempt int, r float64) time.Duration {
	wait := baseWait
	for i := 1; i < attempt && wait < maxWait; i++ {
		wait *= 2
	}
	wait = min(wait, maxWait)
	return wait/2 + time.Duration(r*float64(wait/2))
}

// 处理器负责一种任务，返回错误时安排重试
type Handler func(ctx context.Context, payload []byte) error

// 工作进程每次领取一个任务执行
type Worker struct {
	db       *gorm.DB
	handlers map[string]Handler
	done     tally
	now      func() time.Time // 测试可替换时钟

	// 任务结束时回报等待时间、执行耗时和错误
	Ended func(kind string, waited, ran time.Duration, err error)
}

func NewWorker(db *gorm.DB) *Worker {
	return &Worker{
		db: db, handlers: map[string]Handler{}, now: time.Now,
		Ended: func(string, time.Duration, time.Duration, error) {},
	}
}

// 按任务类型注册处理器
func (w *Worker) Handle(kind string, h Handler) {
	w.handlers[kind] = h
}

type job struct {
	id      int64
	kind    string
	payload []byte
	queued  time.Time
	claimed time.Time
	attempt int // 领取时累计的尝试次数
}

// 用一条语句领取最早到期的任务并标记为运行中
func (w *Worker) claim(ctx context.Context) (job, error) {
	var j job
	now := w.now()
	err := w.db.WithContext(ctx).Raw(`
		update jobs set status = 'running', attempts = attempts + 1, claimed_at = ?
		where id = (
			select id
			from jobs
			where status = 'waiting' and run_at <= ?
			order by run_at, id
			limit 1
			for update skip locked
		)
		returning id, kind, payload, attempts, created_at, claimed_at`, now, now).Row().
		Scan(&j.id, &j.kind, &j.payload, &j.attempt, &j.queued, &j.claimed)
	return j, err
}

// 只有本次领取仍有效时才允许结算。迟到的旧 Worker 不能删除或覆盖新一轮任务。
func (w *Worker) owned(ctx context.Context, j job) *gorm.DB {
	return w.db.WithContext(ctx).Table("jobs").Where(
		"id = ? AND status = 'running' AND attempts = ? AND claimed_at = ?", j.id, j.attempt, j.claimed)
}

// 记录失败原因，安排重试或转入死信
func (w *Worker) fail(ctx context.Context, j job, cause error) error {
	changes := map[string]any{"status": "dead", "last_error": cause.Error()}
	if j.attempt < MaxAttempts {
		changes["status"] = "waiting"
		changes["run_at"] = w.now().Add(backoff(j.attempt, rand.Float64()))
	}
	return w.owned(ctx, j).Updates(changes).Error
}

// 回收运行超时的任务，返回处理数量
func (w *Worker) Sweep(ctx context.Context, timeout time.Duration) (int64, error) {
	result := w.db.WithContext(ctx).Exec(`
		update jobs
		set status = case when attempts >= ? then 'dead' else 'waiting' end,
			last_error = 'its worker went away'
		where status = 'running' and claimed_at < ?`, MaxAttempts, w.now().Add(-timeout))
	return result.RowsAffected, result.Error
}

// 领取并执行一个任务，无到期任务时返回 false
func (w *Worker) RunOne(ctx context.Context) (bool, error) {
	return w.runOne(ctx, nil)
}

func (w *Worker) runOne(ctx context.Context, publish func(context.Context, job) bool) (bool, error) {
	j, err := w.claim(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("claim a job: %w", err)
	}
	start := w.now()
	if publish == nil || !publish(ctx, j) {
		h, ok := w.handlers[j.kind]
		if !ok {
			err = errors.New("no handler")
		} else {
			err = h(ctx, j.payload)
		}
	}
	w.Ended(j.kind, start.Sub(j.queued), w.now().Sub(start), err)
	if err != nil {
		back := w.fail(ctx, j, err)
		err = fmt.Errorf("job %d (%s), attempt %d of %d: %w", j.id, j.kind, j.attempt, MaxAttempts, err)
		return true, errors.Join(err, back)
	}
	result := w.owned(ctx, j).Delete(map[string]any{})
	if result.Error == nil && result.RowsAffected == 1 {
		w.done.add(w.now().Sub(j.queued))
	}
	return true, result.Error
}

// 启动多个并发循环，停止后等待在途任务完成，超出宽限期则取消
func (w *Worker) Run(ctx context.Context, n int, poll, timeout, grace time.Duration) {
	w.run(ctx, n, poll, timeout, grace, w.RunOne)
}

type runOneFunc func(context.Context) (bool, error)

func (w *Worker) run(ctx context.Context, n int, poll, timeout, grace time.Duration, one runOneFunc) {
	// 单独的上下文允许在途任务收尾
	work, cut := context.WithCancel(context.WithoutCancel(ctx))
	defer cut()
	go func() {
		<-ctx.Done()
		select {
		case <-time.After(grace):
			slog.Warn("out of time, jobs in hand are cut off")
			cut()
		case <-work.Done():
		}
	}()
	var loops sync.WaitGroup
	for range n {
		loops.Go(func() { w.loop(ctx, work, poll, one) })
	}
	idle := make(chan struct{})
	go func() {
		loops.Wait()
		close(idle)
	}()
	w.tend(work, idle, timeout)
}

// 统一执行超时回收和统计上报
func (w *Worker) tend(ctx context.Context, idle <-chan struct{}, timeout time.Duration) {
	sweep, report := time.NewTicker(timeout/2), time.NewTicker(every)
	defer sweep.Stop()
	defer report.Stop()
	w.sweep(ctx, timeout)
	last := time.Now()
	for {
		select {
		case <-sweep.C:
			w.sweep(ctx, timeout)
		case <-report.C:
			w.report(time.Since(last))
			last = time.Now()
		case <-idle:
			w.report(time.Since(last))
			return
		}
	}
}

// 反复领取任务，空闲时按间隔轮询
func (w *Worker) loop(ctx, work context.Context, poll time.Duration, one runOneFunc) {
	for ctx.Err() == nil {
		// 允许已领取的任务完成
		ok, err := one(work)
		if err != nil {
			slog.Error("job failed", "error", err)
		}
		if ok {
			continue
		}
		select {
		case <-ctx.Done():
		case <-time.After(poll):
		}
	}
}

// 记录本轮回收结果
func (w *Worker) sweep(ctx context.Context, timeout time.Duration) {
	n, err := w.Sweep(ctx, timeout)
	if err != nil {
		slog.Error("sweep failed", "error", err)
	} else if n > 0 {
		slog.Info("jobs swept", "count", n)
	}
}

// 后台统计上报间隔
const every = 5 * time.Second

// 记录上次报告以来的完成情况
func (w *Worker) report(over time.Duration) {
	waits := w.done.take()
	n := len(waits)
	if n == 0 {
		return
	}
	slog.Info("jobs done", "count", n, "over", over.Round(100*time.Millisecond).String(),
		"per_second", int(float64(n)/over.Seconds()),
		"median_wait", waits[n/2].Round(time.Millisecond).String(),
		"longest_wait", waits[n-1].Round(time.Millisecond).String())
}
