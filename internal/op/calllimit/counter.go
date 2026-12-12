package calllimit

import (
	"context"
	"sync"
	"time"
)

// counterEntry 是一个窗口内的计数。limit 随每次自增刷新（限额可被改成更小/更大）。
type counterEntry struct {
	count   int
	limit   int
	end     int64 // 窗口结束（unix 秒），用于过期回收
	touched time.Time
}

// Counter 是进程内计数存储（不启用 Redis 时的默认实现）。
//
// 之所以自建而不用 store 抽象：限额计数是「key = 窗口」的短生命周期整数，语义是
// INCR + 读，不需要 token bucket 的重填语义；同时选路热路径只读内存快照，
// 计数写是异步的，二者都不该走每次请求的存储 IO。
type Counter struct {
	mu      sync.Mutex
	entries map[string]*counterEntry
}

var defaultCounter = &Counter{entries: make(map[string]*counterEntry)}

// DefaultCounter 返回进程内默认计数器。
func DefaultCounter() *Counter { return defaultCounter }

// Incr 给 key 加 1（必要时创建），返回加后的值。
func (c *Counter) Incr(key string, limit int, end int64) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[key]
	now := time.Now()
	if !ok {
		e = &counterEntry{end: end}
		c.entries[key] = e
	}
	e.count++
	e.limit = limit
	if end > 0 {
		e.end = end
	}
	e.touched = now
	c.purgeLocked(now)
	return e.count
}

// Get 读取 key 的当前计数（不存在返回 0）。
func (c *Counter) Get(key string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e, ok := c.entries[key]; ok {
		return e.count
	}
	return 0
}

// Set 覆盖 key 的计数（手动清零/测试用）。
func (c *Counter) Set(key string, count, limit int, end int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries[key] = &counterEntry{count: count, limit: limit, end: end, touched: time.Now()}
}

// Reset 删除 key（手动清零当前窗口）。
func (c *Counter) Reset(key string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.entries, key)
}

// ResetByPrefix 删除以 prefix 开头的所有 key（限额被删除时清理其所有历史窗口）。
func (c *Counter) ResetByPrefix(prefix string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for k := range c.entries {
		if len(k) >= len(prefix) && k[:len(prefix)] == prefix {
			delete(c.entries, k)
		}
	}
}

// Len 返回当前保留的 key 数量（测试/观测量）。
func (c *Counter) Len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.entries)
}

// purgeLocked 回收已结束的窗口。窗口 key 自带起点，旧窗口永远不会再被读，留着只是占内存。
func (c *Counter) purgeLocked(now time.Time) {
	if len(c.entries) < 1024 {
		return
	}
	for k, e := range c.entries {
		if e.end > 0 && now.Unix() >= e.end {
			delete(c.entries, k)
			continue
		}
		if now.Sub(e.touched) > 48*time.Hour {
			delete(c.entries, k)
		}
	}
}

// 便于测试替换。
var globalCounter = defaultCounter

func counter() *Counter { return globalCounter }

// SetCounterForTest 替换全局计数器（仅测试使用）。
func SetCounterForTest(c *Counter) { globalCounter = c }

// IncrWindow 对某个窗口自增并返回新值。
func IncrWindow(ctx context.Context, key string, limit int, end int64) int {
	_ = ctx
	return counter().Incr(key, limit, end)
}

// WindowCount 读取某个窗口的当前计数。
func WindowCount(key string) int { return counter().Get(key) }
