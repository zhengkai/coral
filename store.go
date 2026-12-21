package coral

import (
	"sync"
	"sync/atomic"
	"time"
)

// Mutations are serialized by the caller. Lookups and size may race with them.
type store[K comparable, V any] interface {
	lookup(K) (V, bool)
	put(K, V)
	remove(K)
	reset()
	size() int
}

func newStore[K comparable, V any](cfg config) store[K, V] {
	if cfg.policy == transient {
		return discard[K, V]{}
	}
	if cfg.ttl > 0 {
		return &expiring[K, V]{policyStore[K, timed[V]](cfg), cfg.ttl}
	}
	return policyStore[K, V](cfg)
}

func plain[K comparable, V any](rw bool) store[K, V] {
	if rw {
		return &locked[K, V]{m: make(map[K]V)}
	}
	return new(concurrent[K, V])
}

// Boxing supports nil interface values in sync.Map.
type box[V any] struct{ v V }

type concurrent[K comparable, V any] struct {
	m sync.Map
	n atomic.Int64
}

func (s *concurrent[K, V]) lookup(k K) (V, bool) {
	if x, ok := s.m.Load(k); ok {
		return x.(box[V]).v, true
	}
	var zero V
	return zero, false
}

func (s *concurrent[K, V]) put(k K, v V) {
	if _, ok := s.m.Swap(k, box[V]{v}); !ok {
		s.n.Add(1)
	}
}

func (s *concurrent[K, V]) remove(k K) {
	if _, ok := s.m.LoadAndDelete(k); ok {
		s.n.Add(-1)
	}
}

func (s *concurrent[K, V]) reset() {
	s.m.Clear()
	s.n.Store(0)
}

func (s *concurrent[K, V]) size() int { return int(s.n.Load()) }

type locked[K comparable, V any] struct {
	mu sync.RWMutex
	m  map[K]V
}

func (s *locked[K, V]) lookup(k K) (V, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	v, ok := s.m[k]
	return v, ok
}

func (s *locked[K, V]) put(k K, v V) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.m[k] = v
}

func (s *locked[K, V]) remove(k K) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.m, k)
}

func (s *locked[K, V]) reset() {
	s.mu.Lock()
	s.m = make(map[K]V)
	s.mu.Unlock()
}

func (s *locked[K, V]) size() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.m)
}

type timed[V any] struct {
	v     V
	until time.Time
}

type expiring[K comparable, V any] struct {
	store[K, timed[V]]
	ttl time.Duration
}

func (s *expiring[K, V]) lookup(k K) (V, bool) {
	if x, ok := s.store.lookup(k); ok && time.Now().Before(x.until) {
		return x.v, true
	}
	var zero V
	return zero, false
}

func (s *expiring[K, V]) put(k K, v V) { s.store.put(k, timed[V]{v, time.Now().Add(s.ttl)}) }

type discard[K comparable, V any] struct{}

func (discard[K, V]) lookup(K) (V, bool) {
	var zero V
	return zero, false
}
func (discard[K, V]) put(K, V)  {}
func (discard[K, V]) remove(K)  {}
func (discard[K, V]) reset()    {}
func (discard[K, V]) size() int { return 0 }
