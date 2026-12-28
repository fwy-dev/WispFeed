// cache 包提供 L1 本地 LRU 缓存 + L2 Redis + L3 回源 + singleflight 防击穿的三级缓存实现。
package cache

import (
	"container/list"
	"math/rand/v2"
	"sync"
	"time"
)

type lruEntry[V any] struct {
	key       string
	val       V
	negative  bool
	expiresAt time.Time
}

// Local 是一个并发安全、有界容量的进程内 LRU + TTL 缓存（L1）。
type Local[V any] struct {
	mu       sync.Mutex
	cap      int
	items    map[string]*list.Element
	order    *list.List
	now      func() time.Time
}

func NewLocal[V any](capacity int) *Local[V] {
	if capacity <= 0 {
		capacity = 4096
	}
	return &Local[V]{
		cap:   capacity,
		items: make(map[string]*list.Element, min(capacity, 256)),
		order: list.New(),
		now:   time.Now,
	}
}

// Get 返回缓存值、是否命中以及是否为空值占位（防穿透）。
func (l *Local[V]) Get(key string) (val V, hit bool, negative bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	elem, ok := l.items[key]
	if !ok {
		return val, false, false
	}
	entry := elem.Value.(*lruEntry[V])
	if l.now().After(entry.expiresAt) {
		l.order.Remove(elem)
		delete(l.items, key)
		return val, false, false
	}
	l.order.MoveToFront(elem)
	return entry.val, true, entry.negative
}

func (l *Local[V]) Set(key string, val V, ttl time.Duration) {
	if ttl <= 0 {
		return
	}
	l.put(key, val, false, ttl)
}

func (l *Local[V]) SetNegative(key string, ttl time.Duration) {
	if ttl <= 0 {
		return
	}
	var zero V
	l.put(key, zero, true, ttl)
}

func (l *Local[V]) put(key string, val V, negative bool, ttl time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	exp := l.now().Add(ttl)
	if elem, ok := l.items[key]; ok {
		entry := elem.Value.(*lruEntry[V])
		entry.val = val
		entry.negative = negative
		entry.expiresAt = exp
		l.order.MoveToFront(elem)
		return
	}
	elem := l.order.PushFront(&lruEntry[V]{
		key:       key,
		val:       val,
		negative:  negative,
		expiresAt: exp,
	})
	l.items[key] = elem
	for l.order.Len() > l.cap {
		oldest := l.order.Back()
		if oldest == nil {
			break
		}
		l.order.Remove(oldest)
		delete(l.items, oldest.Value.(*lruEntry[V]).key)
	}
}

func (l *Local[V]) Delete(keys ...string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, k := range keys {
		if elem, ok := l.items[k]; ok {
			l.order.Remove(elem)
			delete(l.items, k)
		}
	}
}

func (l *Local[V]) Clear() {
	l.mu.Lock()
	defer l.mu.Unlock()
	clear(l.items)
	l.order.Init()
}

func (l *Local[V]) Len() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.order.Len()
}

// JitteredTTL 在基础 TTL 上叠加 [0, jitter) 随机偏移，防止批量缓存同时过期引发雪崩。
func JitteredTTL(base, jitter time.Duration) time.Duration {
	if jitter <= 0 || base <= 0 {
		return base
	}
	return base + time.Duration(rand.Int64N(int64(jitter)))
}
