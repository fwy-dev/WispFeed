package jobs

import (
	"slices"
	"sync"
	"time"
)

// 累计已完成任务的排队耗时
type tally struct {
	mu    sync.Mutex
	waits []time.Duration
}

func (t *tally) add(wait time.Duration) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.waits = append(t.waits, wait)
}

// 按升序取走本轮耗时并重置
func (t *tally) take() []time.Duration {
	t.mu.Lock()
	waits := t.waits
	t.waits = nil
	t.mu.Unlock()
	slices.Sort(waits)
	return waits
}
