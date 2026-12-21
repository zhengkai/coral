package coral

import "time"

// Option configures a cache once, during construction.
type Option func(*config)

type policy uint8

const (
	unbounded policy = iota
	transient
	lru
	clock
)

type config struct {
	rw               bool
	ttl              time.Duration
	stats            *Stats
	policy           policy
	capacity, buffer int
}

func configure(opts []Option) config {
	c := config{buffer: -1}
	for _, o := range opts {
		o(&c)
	}
	if c.buffer < 0 {
		c.buffer = min(1024, c.capacity/10)
	} else if c.policy == unbounded || c.policy == transient {
		panic("coral: eviction buffer requires a capacity")
	}
	if c.policy == transient && (c.ttl != 0 || c.rw) {
		panic("coral: storage option without storage")
	}
	if c.capacity+c.buffer < c.capacity {
		panic("coral: capacity overflow")
	}
	return c
}

// WithRWMutex selects a typed map guarded by sync.RWMutex instead of sync.Map.
func WithRWMutex() Option { return func(c *config) { c.rw = true } }

// WithTTL expires entries d after publication. Reads do not extend the deadline.
func WithTTL(d time.Duration) Option {
	if d <= 0 {
		panic("coral: non-positive TTL")
	}
	return func(c *config) { c.ttl = d }
}

// WithoutCache shares in-flight results only. Len stays zero and Set invalidates.
func WithoutCache() Option {
	return func(c *config) { c.setPolicy(transient) }
}

func (c *config) setPolicy(p policy) {
	if c.policy != unbounded {
		panic("coral: multiple storage policies")
	}
	c.policy = p
}

// WithLRU evicts least recently used entries synchronously.
func WithLRU(capacity int) Option { return bounded(lru, capacity) }

// WithCLOCK enables asynchronous second-chance eviction with a soft capacity.
func WithCLOCK(capacity int) Option { return bounded(clock, capacity) }

func bounded(p policy, n int) Option {
	if n <= 0 {
		panic("coral: non-positive capacity")
	}
	return func(c *config) {
		c.setPolicy(p)
		c.capacity = n
	}
}

// WithEvictBuffer allows n extra entries before pruning. Zero disables slack.
func WithEvictBuffer(n int) Option {
	if n < 0 {
		panic("coral: negative eviction buffer")
	}
	return func(c *config) { c.buffer = n }
}
