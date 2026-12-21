# 验证与性能复测

在仓库根目录运行。Go 1.27，无第三方模块依赖。

```sh
go test -race -shuffle=on -count=10 -cpu=1,2 -timeout=90s ./...
go test -cover ./...
go vet ./...
go fix -diff ./...
```

并发测试用 testing/synctest 和通道控制加载完成与失效次序，TTL 测试使用虚拟时钟。sync.Once 的等待者可能阻塞在互斥锁上，不能用 synctest.Wait 等待它们全部就绪，因此测试在释放加载前先确认 Waits。命中分配检查使用 testing.AllocsPerRun。

## 32 核复测

先快速比较两种后端，之后再单独测配置和写入。建议机器空闲时运行，保留原始输出。性能测试不要开 race 或覆盖率。

```sh
go version
go test -run '^$' -bench '^BenchmarkGet$/(sync|rw)/(hot|spread|mixed)$' \
  -benchmem -cpu 1,2,4,8,16,32 -benchtime 1s -count 5 > backends.txt

go test -run '^$' -bench '^BenchmarkGet$/(ttl|stats|lru|clock)/' \
  -benchmem -cpu 1,8,32 -benchtime 1s -count 5 > features.txt

go test -run '^$' -bench '^Benchmark(Flight|Func|Reload|Evict)$' \
  -benchmem -cpu 1,32 -benchtime 1s -count 5 > writes.txt
```

可用 benchstat 汇总同名基准的多次运行。比较版本时用相同 CPU 配置、参数和机器。需要定位锁竞争时可单独采集一份 profile，采集本身有开销。

```sh
go test -run '^$' -bench '^BenchmarkGet$/lru/spread$' -cpu 32 \
  -benchtime 5s -mutexprofile mutex.out
go tool pprof -top mutex.out
```

## 负载定义

- Get 在计时前写入 8192 个整数键。hot 只查同一个 key，spread 使用每个 worker 独立的伪随机序列。mixed 每个 worker 每 1000 次先 Delete 一次，再 Get。它模拟约 99.9% 命中，实际比例会受并发影响。整数运算和负载选择也算入计时。
- Func 测无捕获闭包的命中。Reload 循环删除并重建一个 key。二者都是串行基准，改变 CPU 数不等于增加工作协程。
- Flight 在同一 key 上使用 WithoutCache 和 RunParallel，回调主动让出一次调度。loads/op 为实际加载次数除以总请求数，受调度和回调耗时影响。
- Evict 从 10,000 个预填条目开始，串行循环写入 32,768 个 key，分别测试 0、100、1000、2000 的缓冲。CLOCK 返回时可能仍有清理未完成，测得的是前台写入成本。这个基准不测读写同时发生时的 P99。
- 并行基准的 ns/op 是总墙钟时间除以完成次数，反映整体吞吐量。线上还应记录命中率、实际加载次数、堆占用和 P99，尤其要观察批量清理期间的延迟。

## 本机样本

Go 1.27.5，linux/amd64，Xeon Silver 4210R，GOMAXPROCS 分别为 1 和 2，GOMEMLIMIT=1500MiB。完整[原始输出](testdata/go1.27.5-linux-amd64.txt)来自一次短测。

```sh
go test -run '^$' -bench . -benchmem -cpu 1,2 -benchtime 200ms
```

| Get，ns/op | 单核同 key | 双核同 key | 单核分散 | 双核分散 |
| --- | ---: | ---: | ---: | ---: |
| sync.Map | 45.10 | 31.11 | 86.13 | 47.53 |
| RWMutex | 43.37 | 91.26 | 54.12 | 85.92 |
| TTL | 128.3 | 68.44 | 210.9 | 117.2 |
| Stats | 54.69 | 54.92 | 100.7 | 72.60 |
| LRU | 62.03 | 83.20 | 200.1 | 388.7 |
| CLOCK | 56.45 | 27.78 | 123.1 | 67.95 |

表内样本都是 0 B/op、0 allocs/op。单次短测的微小差异不能用来判断优劣。mixed 的平均分配次数可能被截断为零，单看 Reload 可以看到缺失路径上的开销。
