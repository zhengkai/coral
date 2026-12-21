package coral

import (
	"errors"
	"fmt"
	"math"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func variants(t *testing.T, test func(*testing.T, []Option)) {
	t.Helper()
	for _, rw := range []bool{false, true} {
		for name, policy := range map[string][]Option{"plain": nil, "lru": {WithLRU(10)}, "clock": {WithCLOCK(10)}} {
			opts := policy
			if rw {
				opts = append(opts, WithRWMutex())
			}
			t.Run(fmt.Sprintf("%s/rw=%t", name, rw), func(t *testing.T) { test(t, opts) })
		}
	}
}

func TestCoalesce(t *testing.T) {
	variants(t, func(t *testing.T, opts []Option) {
		synctest.Test(t, func(t *testing.T) {
			var stats Stats
			c := NewFunc[int, int](append(opts, WithStats(&stats))...)
			gate := make(chan struct{})
			var loads atomic.Int32
			for range 32 {
				go func() {
					v, err := c.Get(1, func() (int, error) { loads.Add(1); <-gate; return 42, nil })
					if err != nil || v != 42 {
						t.Errorf("got %d %v", v, err)
					}
				}()
			}
			for stats.Snapshot().Waits != 31 || loads.Load() == 0 {
				runtime.Gosched()
			}
			if loads.Load() != 1 || c.Len() != 0 {
				t.Fatal(loads.Load(), c.Len())
			}
			// Independent keys must make progress before the first load finishes.
			c.Get(2, func() (int, error) { return 2, nil })
			close(gate)
			synctest.Wait()
			c.Get(1, func() (int, error) { panic("hit called loader") })
			if got := stats.Snapshot(); got != (Snapshot{Hits: 1, Misses: 2, Waits: 31}) {
				t.Fatal(got)
			}
		})
	})
}

func TestInvalidate(t *testing.T) {
	for _, action := range []string{"set", "delete", "clear"} {
		t.Run(action, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c := NewFunc[string, int]()
				first, second := make(chan struct{}), make(chan struct{})
				go func() {
					v, _ := c.Get("k", func() (int, error) { <-first; return 1, nil })
					if v != 1 {
						t.Error(v)
					}
				}()
				synctest.Wait()
				switch action {
				case "set":
					c.Set("k", 2)
				case "delete":
					c.Delete("k")
				case "clear":
					c.Clear()
				}
				go c.Get("k", func() (int, error) { <-second; return 2, nil })
				synctest.Wait()
				close(first)
				synctest.Wait()
				if action != "set" && c.Len() != 0 {
					t.Error("stale result published")
				}
				close(second)
				synctest.Wait()
				if v, _ := c.Get("k", func() (int, error) { return 3, nil }); v != 2 {
					t.Fatal(v)
				}
			})
		})
	}
}

func TestRetry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var s Stats
		c := NewFunc[int, int](WithStats(&s))
		gate := make(chan struct{})
		failure := errors.New("failed")
		for range 4 {
			go func() {
				_, err := c.Get(0, func() (int, error) { <-gate; return 0, failure })
				if err != failure {
					t.Error(err)
				}
			}()
		}
		for s.Snapshot().Waits != 3 {
			runtime.Gosched()
		}
		close(gate)
		synctest.Wait()
		if c.Len() != 0 || s.Snapshot() != (Snapshot{Misses: 1, Waits: 3, Errors: 1}) {
			t.Fatal(s.Snapshot())
		}
		func() {
			defer func() {
				if recover() != "bad" {
					t.Error("panic lost")
				}
			}()
			c.Get(0, func() (int, error) { panic("bad") })
		}()
		if v, _ := c.Get(0, func() (int, error) { return 7, nil }); v != 7 {
			t.Fatal(v)
		}
	})
}

func TestTTL(t *testing.T) {
	variants(t, func(t *testing.T, opts []Option) {
		synctest.Test(t, func(t *testing.T) {
			count := 0
			c := New(func(k int) (int, error) {
				count++
				time.Sleep(time.Minute)
				return count, nil
			}, append(opts, WithTTL(time.Second))...)
			check := func(want int) {
				t.Helper()
				if got, err := c.Get(0); got != want || err != nil {
					t.Fatalf("got %v %v want %v", got, err, want)
				}
			}
			check(1)
			time.Sleep(time.Second - time.Nanosecond)
			check(1)
			time.Sleep(time.Nanosecond)
			check(2)
			c.Set(0, 10)
			check(10)
			time.Sleep(time.Second)
			check(3)
			if c.Len() != 1 {
				t.Fatal(c.Len())
			}
			c.Delete(0)
			check(4)
			c.Clear()
			if c.Len() != 0 {
				t.Fatal(c.Len())
			}
		})
	})
}

func TestEvict(t *testing.T) {
	for _, opt := range []Option{WithLRU(2), WithCLOCK(2)} {
		synctest.Test(t, func(t *testing.T) {
			var s Stats
			c := New(func(k int) (int, error) { return -k, nil }, WithStats(&s), WithEvictBuffer(1), opt)
			for _, i := range []int{1, 2, 3, 3} {
				c.Set(i, i)
			}
			synctest.Wait()
			if c.Len() != 3 {
				t.Fatal(c.Len())
			}
			c.Get(1)
			c.Set(4, 4)
			synctest.Wait()
			if c.Len() != 2 || s.Snapshot().Evictions != 2 {
				t.Fatal(c.Len(), s.Snapshot())
			}
			for _, i := range []int{1, 4, -2} {
				if got, _ := c.Get(max(i, -i)); got != i {
					t.Fatal(got, i)
				}
			}
		})
	}
}

func TestNil(t *testing.T) {
	variants(t, func(t *testing.T, opts []Option) {
		c := NewFunc[any, any](opts...)
		c.Set(nil, nil)
		if v, err := c.Get(nil, func() (any, error) { panic("unexpected miss") }); v != nil || err != nil {
			t.Fatal(v, err)
		}
		for i := range 30 {
			c.Set(i, i)
		}
	})
}

func TestStress(t *testing.T) {
	variants(t, func(t *testing.T, opts []Option) {
		var stats Stats
		c := New(func(k int) (int, error) { return k, nil }, append(opts, WithStats(&stats))...)
		var wg sync.WaitGroup
		for id := range 8 {
			wg.Go(func() {
				for i := range 500 {
					k := (i + id) % 32
					switch i % 41 {
					case 0:
						c.Clear()
					case 1, 2:
						c.Delete(k)
					case 3, 4:
						c.Set(k, k)
					case 5:
						_ = stats.Snapshot()
						_ = c.Len()
					default:
						if v, err := c.Get(k); v != k || err != nil {
							t.Errorf("%d: %d %v", k, v, err)
							return
						}
					}
				}
			})
		}
		wg.Wait()
	})
}

func TestInvalid(t *testing.T) {
	for _, f := range []func(){
		func() { New[int, int](nil) },
		func() { NewFunc[int, int](WithoutCache(), WithTTL(time.Second)) },
		func() { NewFunc[float64, int]().Set(math.NaN(), 0) },
		func() { NewFunc[int, int]().Get(1, nil) },
		func() { WithTTL(0) },
		func() { WithLRU(0) },
		func() { WithEvictBuffer(-1) },
		func() { WithStats(nil) },
		func() { NewFunc[int, int](WithCLOCK(1), WithLRU(1)) },
		func() { NewFunc[int, int](WithEvictBuffer(1)) },
		func() { NewFunc[int, int](WithCLOCK(math.MaxInt), WithEvictBuffer(1)) },
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Error("expected panic")
				}
			}()
			f()
		}()
	}
}

func TestWithoutCache(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var s Stats
		gate := make(chan struct{})
		var calls atomic.Int32
		c := New(func(k int) (int, error) { calls.Add(1); <-gate; return k, nil }, WithoutCache(), WithStats(&s))
		for range 2 {
			go func() {
				if v, err := c.Get(1); v != 1 || err != nil {
					t.Error(v, err)
				}
			}()
		}
		for s.Snapshot().Waits != 1 {
			runtime.Gosched()
		}
		close(gate)
		synctest.Wait()
		c.Set(1, 100)
		if v, _ := c.Get(1); v != 1 || calls.Load() != 2 || c.Len() != 0 {
			t.Fatal(v, calls.Load(), c.Len())
		}
		c.Delete(1)
		c.Clear()
	})
}

func TestHitAllocations(t *testing.T) {
	variants(t, func(t *testing.T, opts []Option) {
		c := New(identity, opts...)
		c.Set(1, 42)
		if n := testing.AllocsPerRun(1000, func() {
			if v, err := c.Get(1); v != 42 || err != nil {
				panic("bad hit")
			}
		}); n != 0 {
			t.Errorf("allocations per hit: %g", n)
		}
	})
}

func TestClosureSelection(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := NewFunc[string, string](WithStats(new(Stats)))
		gate := make(chan struct{})
		go c.Get("a", func() (string, error) { <-gate; return "first", nil })
		synctest.Wait()
		close(gate)
		if v, err := c.Get("a", func() (string, error) { panic("second callback") }); v != "first" || err != nil {
			t.Fatal(v, err)
		}
	})
}
