package coral

import (
	"container/list"
	"sync"
	"sync/atomic"
)

func policyStore[K comparable, V any](cfg config) store[K, V] {
	if cfg.policy == unbounded {
		return plain[K, V](cfg.rw)
	}
	q := &queue[K, V]{items: plain[K, *node[V]](cfg.rw), target: cfg.capacity, high: cfg.capacity + cfg.buffer, stats: cfg.stats}
	if cfg.policy == clock {
		return &secondChance[K, V]{queue: q}
	}
	return q
}

type node[V any] struct {
	value V // Immutable after publication, including when Set replaces an entry.
	pos   *list.Element
	used  atomic.Bool
}

// queue owns all list mutations, including removal from the index.
type queue[K comparable, V any] struct {
	mu           sync.Mutex
	items        store[K, *node[V]]
	order        list.List
	target, high int
	stats        *Stats
}

func (q *queue[K, V]) lookup(k K) (V, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if n, ok := q.items.lookup(k); ok {
		q.order.MoveToFront(n.pos)
		return n.value, true
	}
	var zero V
	return zero, false
}

func (q *queue[K, V]) insert(k K, v V) {
	if old, ok := q.items.lookup(k); ok {
		q.order.Remove(old.pos)
	}
	q.items.put(k, &node[V]{value: v, pos: q.order.PushFront(box[K]{k})})
}

func (q *queue[K, V]) put(k K, v V) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.insert(k, v)
	if q.order.Len() > q.high {
		for q.order.Len() > q.target {
			q.drop(q.order.Back())
		}
	}
}

func (q *queue[K, V]) drop(e *list.Element) {
	q.items.remove(q.order.Remove(e).(box[K]).v)
	if q.stats != nil {
		q.stats.evictions.Add(1)
	}
}

func (q *queue[K, V]) remove(k K) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if n, ok := q.items.lookup(k); ok {
		q.order.Remove(n.pos)
		q.items.remove(k)
	}
}

func (q *queue[K, V]) reset() {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.items.reset()
	q.order.Init()
}

func (q *queue[K, V]) size() int { return q.items.size() }

type secondChance[K comparable, V any] struct {
	*queue[K, V]
	running bool
}

func (s *secondChance[K, V]) lookup(k K) (V, bool) {
	if n, ok := s.items.lookup(k); ok {
		if !n.used.Load() {
			n.used.Store(true)
		}
		return n.value, true
	}
	var zero V
	return zero, false
}

func (s *secondChance[K, V]) put(k K, v V) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.insert(k, v)
	if !s.running && s.order.Len() > s.high {
		s.running = true
		go s.prune()
	}
}

func (s *secondChance[K, V]) prune() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.running = false
	if s.order.Len() <= s.high {
		return
	}
	// Bound the scan even if readers continually mark every candidate.
	budget := s.order.Len()
	for s.order.Len() > s.target {
		e := s.order.Back()
		if budget > 0 {
			budget--
			n, _ := s.items.lookup(e.Value.(box[K]).v)
			if n.used.Swap(false) {
				s.order.MoveToFront(e)
				continue
			}
		}
		s.drop(e)
	}
}
