// likes 包处理点赞和计数
package likes

import (
	"context"
	"errors"
	"log/slog"
	"sync/atomic"
	"time"

	"github.com/fwy-dev/WispFeed/internal/hot"
	"github.com/prometheus/client_golang/prometheus"
)

var ErrNoPost = errors.New("no such post")

// 写入器限定在事务内，增删方法返回记录是否变化
type Writer interface {
	Add(user, post int64) (bool, error)
	Remove(user, post int64) (bool, error)
	EnqueueNotification(ctx context.Context, user, post int64) error
	Delta(post int64, change int) error
}

type Repository interface {
	Transaction(ctx context.Context, fn func(Writer) error) error
	Fold(ctx context.Context) (int64, error)
}

type Service struct {
	repo         Repository
	hot          hot.Recorder
	foldBatches  atomic.Int64
	foldedDeltas atomic.Int64
	foldErrors   atomic.Int64
}

func NewService(repo Repository) *Service { return &Service{repo: repo} }

func (s *Service) RegisterMetrics(reg prometheus.Registerer) {
	if reg == nil {
		return
	}
	_ = reg.Register(prometheus.NewCounterFunc(prometheus.CounterOpts{
		Name: "feed_like_folds_total",
		Help: "Completed like_deltas fold batches executed by the worker.",
	}, func() float64 { return float64(s.foldBatches.Load()) }))
	_ = reg.Register(prometheus.NewCounterFunc(prometheus.CounterOpts{
		Name: "feed_like_deltas_folded_total",
		Help: "Total like_deltas rows merged into posts.likes_count.",
	}, func() float64 { return float64(s.foldedDeltas.Load()) }))
	_ = reg.Register(prometheus.NewCounterFunc(prometheus.CounterOpts{
		Name: "feed_like_fold_errors_total",
		Help: "Failed like_deltas fold attempts.",
	}, func() float64 { return float64(s.foldErrors.Load()) }))
}

func (s *Service) WithHot(rec hot.Recorder) *Service {
	s.hot = rec
	return s
}

func (s *Service) Like(ctx context.Context, user, post int64) error {
	var changed bool
	err := s.repo.Transaction(ctx, func(tx Writer) error {
		added, err := tx.Add(user, post)
		if err != nil || !added {
			return err
		}
		if err := tx.EnqueueNotification(ctx, user, post); err != nil {
			return err
		}
		if err := tx.Delta(post, 1); err != nil {
			return err
		}
		changed = true
		return nil
	})
	if err == nil && changed && s.hot != nil {
		s.hot.Record(ctx, post, hot.LikeWeight)
	}
	return err
}

func (s *Service) Unlike(ctx context.Context, user, post int64) error {
	var changed bool
	err := s.repo.Transaction(ctx, func(tx Writer) error {
		removed, err := tx.Remove(user, post)
		if err != nil || !removed {
			return err
		}
		if err := tx.Delta(post, -1); err != nil {
			return err
		}
		changed = true
		return nil
	})
	if err == nil && changed && s.hot != nil {
		s.hot.Record(ctx, post, -hot.LikeWeight)
	}
	return err
}

// 按周期合并增量，直到上下文取消
func (s *Service) FoldEvery(ctx context.Context, every time.Duration) {
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			n, err := s.repo.Fold(ctx)
			if err != nil {
				s.foldErrors.Add(1)
				slog.Error("likes were not folded", "error", err)
				continue
			}
			if n > 0 {
				s.foldBatches.Add(1)
				s.foldedDeltas.Add(n)
			}
		}
	}
}
