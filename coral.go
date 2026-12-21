// Package coral provides concurrent, process-local caches with per-key load coalescing.
package coral

import "sync"

// Loader computes a value. Errors are shared with waiters but never cached.
type Loader[K comparable, V any] func(K) (V, error)

// Entries manages stored values. All methods are safe for concurrent use.
type Entries[K comparable, V any] interface {
	Set(K, V)
	Delete(K)
	Clear()
	// Len counts resident entries, including expired entries, excluding pending loads.
	Len() int
}

// Cache binds a loader at construction.
type Cache[K comparable, V any] interface {
	Entries[K, V]
	Get(K) (V, error)
}

// FuncCache uses the first registered callback for a given key.
// All concurrent callers sharing that load receive its result.
type FuncCache[K comparable, V any] interface {
	Entries[K, V]
	Get(K, func() (V, error)) (V, error)
}

// New creates an unbounded cache by default.
func New[K comparable, V any](load Loader[K, V], opts ...Option) Cache[K, V] {
	if load == nil {
		panic("coral: nil loader")
	}
	c, stats := build(load, opts)
	if stats != nil {
		return measuredBound[K, V]{&measured[K, V]{c, stats}}
	}
	return bound[K, V]{c}
}

// NewFunc creates a cache with a per-call loader. Pass a non-nil callback.
func NewFunc[K comparable, V any](opts ...Option) FuncCache[K, V] {
	c, stats := build[K, V](nil, opts)
	if stats != nil {
		return measuredDynamic[K, V]{&measured[K, V]{c, stats}}
	}
	return dynamic[K, V]{c}
}

// Concrete adapters keep the common path free of an extra interface dispatch.
type bound[K comparable, V any] struct{ *core[K, V] }
type dynamic[K comparable, V any] struct{ *core[K, V] }
type measuredBound[K comparable, V any] struct{ *measured[K, V] }
type measuredDynamic[K comparable, V any] struct{ *measured[K, V] }

func (c bound[K, V]) Get(k K) (V, error)                                { return c.get(k, nil) }
func (c dynamic[K, V]) Get(k K, f func() (V, error)) (V, error)         { return c.get(k, f) }
func (c measuredBound[K, V]) Get(k K) (V, error)                        { return c.get(k, nil) }
func (c measuredDynamic[K, V]) Get(k K, f func() (V, error)) (V, error) { return c.get(k, f) }

func build[K comparable, V any](load Loader[K, V], opts []Option) (*core[K, V], *Stats) {
	cfg := configure(opts)
	return &core[K, V]{values: newStore[K, V](cfg), load: load, pending: make(map[K]*flight[V])}, cfg.stats
}

type flight[V any] struct{ run func() (V, error) }

type core[K comparable, V any] struct {
	values store[K, V]
	load   Loader[K, V]
	// Serializes registration, publication and invalidation. Never held during a load.
	mu      sync.Mutex
	pending map[K]*flight[V]
}

func (c *core[K, V]) get(k K, f func() (V, error)) (V, error) {
	if v, ok := c.values.lookup(k); ok {
		return v, nil
	}
	return c.miss(k, f, nil)
}

func (c *core[K, V]) miss(k K, f func() (V, error), stats *Stats) (V, error) {
	checkKey(k)
	c.mu.Lock()
	if v, ok := c.values.lookup(k); ok {
		c.mu.Unlock()
		if stats != nil {
			stats.hits.Add(1)
		}
		return v, nil
	}
	if p := c.pending[k]; p != nil {
		c.mu.Unlock()
		if stats != nil {
			stats.waits.Add(1)
		}
		return p.run()
	}
	p := new(flight[V])
	p.run = sync.OnceValues(func() (v V, err error) {
		success := false
		defer func() {
			// Also detach the flight if the loader panics or calls Goexit.
			c.mu.Lock()
			defer c.mu.Unlock()
			if c.pending[k] == p {
				delete(c.pending, k)
				if success {
					c.values.put(k, v)
				}
			}
		}()
		if f != nil {
			v, err = f()
		} else if c.load != nil {
			v, err = c.load(k)
		} else {
			panic("coral: nil callback")
		}
		success = err == nil
		if stats != nil && err != nil {
			stats.errors.Add(1)
		}
		return
	})
	c.pending[k] = p
	c.mu.Unlock()
	if stats != nil {
		stats.misses.Add(1)
	}
	return p.run()
}

// Non-reflexive keys cannot be found again for publication or eviction.
func checkKey[K comparable](k K) {
	if k != k {
		panic("coral: non-reflexive key")
	}
}

func (c *core[K, V]) Set(k K, v V) {
	checkKey(k)
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.pending, k)
	c.values.put(k, v)
}

func (c *core[K, V]) Delete(k K) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.pending, k)
	c.values.remove(k)
}

func (c *core[K, V]) Clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	clear(c.pending)
	c.values.reset()
}

func (c *core[K, V]) Len() int { return c.values.size() }
