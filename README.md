# Coral

[![Unit testing](https://github.com/zhengkai/coral/actions/workflows/unit-testing.yml/badge.svg)](https://github.com/zhengkai/coral/actions/workflows/unit-testing.yml)
[![Coverage Status](https://coveralls.io/repos/github/zhengkai/coral/badge.svg?branch=v3)](https://coveralls.io/github/zhengkai/coral?branch=v3)

Coral 是一个只依赖 Go 标准库的进程内缓存，适合**多个 goroutine 会同时请求同一份数据，而加载一次又比较贵**的场景。

假设一份商品详情刚过期，100 个请求同时到达。即使用了并发安全的 map，100 个请求也可能都查到缓存未命中，接着各自查询数据库。Coral 把查找和加载放在一次 `Get` 里。共享同一个缓存实例时，第一个请求登记加载，加载期间到达的同 key 请求等待并共享结果。其他 key 可以同时加载。

## 什么时候用 Coral

先问两个问题。**同时到来的请求能共享一次计算吗？计算完成后，后来的请求还能复用结果吗？** 第一个问题决定能否合并请求，第二个问题决定是否保留结果。

| 场景 | 建议用法（v3） |
| --- | --- |
| 解析模板、编译正则、构造可并发复用的客户端，key 数量有限 | `New(load)`，成功后一直复用，配置变更时主动 `Delete` |
| 商品详情、配置查询等读多写少的数据，允许短时间过期 | `WithTTL(d)` 限制复用时间，写入成功后也可以主动更新或失效 |
| 同一时刻多个请求查询实时状态，下一批必须重新查询 | `WithoutCache()`，只合并进行中的请求 |
| 加载时需要当前请求提供的参数，命中时可以省去昂贵的准备工作 | `NewFunc`，把准备工作放进传给 `Get` 的闭包 |
| key 持续增加，希望控制驻留条数 | 优先评估 `WithCLOCK(n)`。需要精确的最近访问顺序时用 `WithLRU(n)` |

**不适合合并**的操作包括扣款、发送消息、记录每次访问等必须逐次执行的动作。多个服务实例各自持有缓存，Coral 无法保证整个集群只查询一次。若几乎每个 key 都只访问一次，又没有同时到达的重复请求，直接调用原函数通常更简单。

## 快速上手

以下示例使用 v3，要求 Go 1.27。已有一个形如 `func(K) (V, error)` 的函数，就可以直接交给 Coral。缓存实例应创建一次，由请求处理函数共享。

```go
package main

import (
    "fmt"
    "regexp"

    "github.com/zhengkai/coral/v3"
)

var patterns = coral.New(regexp.Compile, coral.WithCLOCK(1_000))

func main() {
    re, err := patterns.Get("^[a-z]+$")
    if err != nil {
        panic(err)
    }
    fmt.Println(re.MatchString("coral")) // true
}
```

如果每次都要从上游取最新结果，只需在构造时选择 `coral.New(loadStatus, coral.WithoutCache())`。同一次加载的参与者会收到相同的错误，后续调用可以重试。

默认使用 `sync.Map`，无限容量，永不过期，无统计、无后台任务。成功结果包括零值和 nil 都可以缓存。

## 构造参数来自当前请求

```go
users := coral.NewFunc[int, *User](coral.WithCLOCK(10_000))

user, err := users.Get(id, func() (*User, error) {
    return loadUserFromReplica(id, replica)
})
```

命中时不会调用闭包。未命中时，第一个登记的闭包决定这次加载，其他调用方的闭包会被忽略。把昂贵的参数构造放在闭包里面。捕获外部变量的闭包本身仍可能分配内存。

凡是会改变结果身份的参数都应放入 key，例如租户、权限范围和语言。不要让共享结果依赖某一请求独有的身份。闭包捕获的 context 若取消，可能使整批调用失败。等待方没有单独取消机制。

## 在构造时组合功能

```go
var stats coral.Stats
users := coral.New(loadUser,
    coral.WithRWMutex(),
    coral.WithLRU(10_000),
    coral.WithEvictBuffer(500),
    coral.WithTTL(15*time.Minute),
    coral.WithStats(&stats),
)

users.Set(42, user)
users.Delete(42)
n := users.Len()
users.Clear()
snapshot := stats.Snapshot()
```

| 选项 | 语义 |
| --- | --- |
| `WithRWMutex()` | 使用原生泛型 map + 读写锁，便于在真实负载下与默认后端比较 |
| `WithTTL(d)` | 在成功写入或 Set 时计算固定截止时间。读取不续期，达到截止时间视为未命中 |
| `WithStats(&s)` | 启用原子计数，可以让多个缓存共用同一个统计对象 |
| `WithLRU(n)` | 精确更新访问顺序，超过高水位的写入同步清理到 n |
| `WithCLOCK(n)` | 近似淘汰，命中标记访问位，超过高水位异步清理。容量为软限制 |
| `WithEvictBuffer(b)` | 高水位为 n+b，默认 b 为 min(n/10, 1024)。设为 0 即不留缓冲 |
| `WithoutCache()` | 只合并正在进行的加载。Len 恒为 0，Set 只使旧加载失效 |

例如 `WithLRU(10_000)` 允许保留 11,000 条，第 11,001 条写入后清理至 10,000 条。CLOCK 可能在任务开始前继续增长，无需 Close。

TTL 使用惰性检查。过期条目仍占用内存和容量，直到被覆盖、删除、淘汰或 Clear。大量一次性 key 应搭配容量限制。Len 统计驻留项，包含过期项，不含加载中的 key。并发写入时只适合观测。

LRU、CLOCK 和 WithoutCache 三选一，也可以全部省略。缓冲需要容量策略，WithoutCache 不接受 TTL 或存储后端选项。容量和 TTL 必须为正，缓冲非负。无效配置在构造阶段 panic。重复指定 TTL、统计对象或缓冲以最后一次为准。

## 并发约定

- Set、Delete 和 Clear 会切断相应的旧加载。已经参与旧加载的调用方仍能拿到旧结果，旧加载完成后不会覆盖新值。失效前后的回调可能同时运行。
- 缓存操作可并发调用。缓存不会复制指针、切片或 map 指向的内容，调用方负责这些内容的同步。
- key 必须能作为 Go map 的键且与自身相等，避免 NaN 及含 NaN 的结构。加载函数必须非 nil，不能递归等待自己的 key，也应避免跨 key 循环依赖。
- 加载 panic 会传播给参与者，后续可重新加载。不要在回调中调用 runtime.Goexit。
- 统计对象首次使用后不要复制。Hits 是命中，Misses 是新登记的加载，Waits 是加入现有加载的请求，Errors 是返回错误的加载次数，Evictions 是容量淘汰条数。Clear 保留统计。快照逐项原子读取，跨字段不保证同一时刻。

## 版本和文档

| 版本 | 模块 | 入口 |
| --- | --- | --- |
| v3，Go 1.27，独立开发版本 | `github.com/zhengkai/coral/v3` | [可执行示例](example_test.go) · [设计取舍](DESIGN.md) · [基准测试](BENCHMARKS.md) |
| v2，Go 1.21 | `github.com/zhengkai/coral/v2` | [Go Reference](https://pkg.go.dev/github.com/zhengkai/coral/v2) · [源码](v2/) |

两个版本的 API 不兼容。已有 v2 项目可继续用 `go get github.com/zhengkai/coral/v2`。本地体验 v3 可在仓库根目录运行 `go test -v -run '^Example' ./...`。

## 署名与许可

Coral 由郑凯创建。v3 的 AI 协作者署名为 **GPT-6.3-Astra**，参与了接口设计、代码实现、测试和文档编写。

项目采用 [MIT + NO CLAUDE 许可证（MITNC-1.0）](LICENSE)。
