package coral

import "sync/atomic"

// Stats accumulates counters across caches. Do not copy after first use.
type Stats struct{ hits, misses, waits, errors, evictions atomic.Uint64 }

// Snapshot contains independently sampled cumulative counters.
type Snapshot struct {
	Hits, Misses, Waits, Errors, Evictions uint64
}

// Snapshot returns current totals without resetting them.
func (s *Stats) Snapshot() Snapshot {
	return Snapshot{s.hits.Load(), s.misses.Load(), s.waits.Load(), s.errors.Load(), s.evictions.Load()}
}

// WithStats records hits, new loads, coalesced calls, failed loads and capacity evictions.
func WithStats(s *Stats) Option {
	if s == nil {
		panic("coral: nil stats")
	}
	return func(c *config) { c.stats = s }
}

type measured[K comparable, V any] struct {
	*core[K, V]
	stats *Stats
}

func (c *measured[K, V]) get(k K, f func() (V, error)) (V, error) {
	if v, ok := c.values.lookup(k); ok {
		c.stats.hits.Add(1)
		return v, nil
	}
	return c.miss(k, f, c.stats)
}
