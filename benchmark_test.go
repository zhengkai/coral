package coral

import (
	"fmt"
	"runtime"
	"sync/atomic"
	"testing"
	"time"
)

func identity(k int) (int, error) { return k, nil }

func BenchmarkGet(b *testing.B) {
	for _, tc := range []struct {
		name string
		opts []Option
	}{
		{"sync", nil}, {"rw", []Option{WithRWMutex()}}, {"ttl", []Option{WithTTL(time.Hour)}},
		{"stats", []Option{WithStats(new(Stats))}}, {"lru", []Option{WithLRU(10000)}}, {"clock", []Option{WithCLOCK(10000)}},
	} {
		for _, work := range []string{"hot", "spread", "mixed"} {
			b.Run(tc.name+"/"+work, func(b *testing.B) {
				c := New(identity, tc.opts...)
				for i := range 8192 {
					c.Set(i, i)
				}
				var seq atomic.Uint64
				mask := 8191
				if work == "hot" {
					mask = 0
				}
				mixed := work == "mixed"
				b.ReportAllocs()
				b.ResetTimer()
				b.RunParallel(func(pb *testing.PB) {
					x := seq.Add(1)
					count := 0
					for pb.Next() {
						x ^= x << 13
						x ^= x >> 7
						x ^= x << 17
						k := int(x) & mask
						if mixed {
							count++
							if count == 1000 {
								c.Delete(k)
								count = 0
							}
						}
						if v, err := c.Get(k); v != k || err != nil {
							b.Error(k, v, err)
							return
						}
					}
				})
			})
		}
	}
}

func BenchmarkFunc(b *testing.B) {
	c := NewFunc[int, int]()
	c.Set(1, 1)
	b.ReportAllocs()
	for b.Loop() {
		c.Get(1, func() (int, error) { return 1, nil })
	}
}

func BenchmarkReload(b *testing.B) {
	c := New(identity)
	b.ReportAllocs()
	for b.Loop() {
		c.Delete(1)
		c.Get(1)
	}
}

func BenchmarkEvict(b *testing.B) {
	for _, p := range []struct {
		name string
		opt  Option
	}{{"lru", WithLRU(10000)}, {"clock", WithCLOCK(10000)}} {
		for _, buffer := range []int{0, 100, 1000, 2000} {
			b.Run(fmt.Sprintf("%s/buffer=%d", p.name, buffer), func(b *testing.B) {
				c := New(identity, p.opt, WithEvictBuffer(buffer))
				for i := range 10000 {
					c.Set(i, i)
				}
				i := 10000
				b.ReportAllocs()
				for b.Loop() {
					c.Set(i%32768, i)
					i++
				}
			})
		}
	}
}

// BenchmarkFlight exercises a shared key with no persistent value.
// loads/op measures how many callbacks actually ran per request.
func BenchmarkFlight(b *testing.B) {
	var calls atomic.Uint64
	c := New(func(k int) (int, error) {
		calls.Add(1)
		runtime.Gosched()
		return k, nil
	}, WithoutCache())
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			c.Get(1)
		}
	})
	b.ReportMetric(float64(calls.Load())/float64(b.N), "loads/op")
}
