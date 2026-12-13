// Package freq enforces frequency caps: at most N impressions per user per campaign per window.
package freq

import (
	"context"
	"errors"
	"hash/fnv"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gerardrecinto/adserve/internal/respclient"
)

// Store is the seam between the decision engine and wherever counts live.
// Allow counts one more impression for key and reports whether it stays within cap.
// A request over the cap is not counted.
type Store interface {
	Allow(ctx context.Context, key string, cap int, window time.Duration) (bool, error)
}

// Key builds the counter key for a campaign and user.
func Key(campaign uint32, user uint64) string {
	b := make([]byte, 0, 24)
	b = append(b, 'f', ':')
	b = strconv.AppendUint(b, uint64(campaign), 10)
	b = append(b, ':')
	b = strconv.AppendUint(b, user, 36)
	return string(b)
}

const shards = 64

type entry struct {
	n       int
	expires time.Time
}

type shard struct {
	mu sync.Mutex
	m  map[string]entry
}

// Memory is a sharded in-process Store. Counts vanish on restart and are not shared between instances.
type Memory struct {
	Now func() time.Time
	s   [shards]shard
}

func NewMemory() *Memory {
	m := &Memory{Now: time.Now}
	for i := range m.s {
		m.s[i].m = make(map[string]entry)
	}
	return m
}

func (m *Memory) Allow(_ context.Context, key string, cap int, window time.Duration) (bool, error) {
	h := fnv.New32a()
	_, _ = h.Write([]byte(key))
	sh := &m.s[h.Sum32()%shards]
	now := m.Now()
	sh.mu.Lock()
	defer sh.mu.Unlock()
	e, ok := sh.m[key]
	if !ok || !now.Before(e.expires) {
		e = entry{expires: now.Add(window)}
		if len(sh.m) > 50_000 { // keep each shard bounded: drop expired entries
			for k, v := range sh.m {
				if !now.Before(v.expires) {
					delete(sh.m, k)
				}
			}
		}
	}
	if e.n >= cap {
		sh.m[key] = e
		return false, nil
	}
	e.n++
	sh.m[key] = e
	return true, nil
}

// luaAllow counts atomically on the server: no read then write race between instances.
const luaAllow = `local c = tonumber(redis.call('GET', KEYS[1]) or '0')
if c >= tonumber(ARGV[1]) then return 0 end
c = redis.call('INCR', KEYS[1])
if c == 1 then redis.call('EXPIRE', KEYS[1], ARGV[2]) end
return 1`

// Redis shares counts between ad server instances.
type Redis struct{ C *respclient.Client }

func (r Redis) Allow(ctx context.Context, key string, cap int, window time.Duration) (bool, error) {
	secs := int64(window / time.Second)
	if secs < 1 {
		secs = 1
	}
	rep, err := r.C.Do(ctx, "EVAL", luaAllow, "1", key, strconv.Itoa(cap), strconv.FormatInt(secs, 10))
	if err != nil {
		return false, err
	}
	return rep.Int == 1, nil
}

// ErrOpen is returned while the breaker is open.
var ErrOpen = errors.New("freq: store unavailable, breaker open")

// Breaker stops calling a failing Store for Cooldown after Threshold failures in a row,
// so a hung Redis costs one fast error instead of a timeout on every request.
type Breaker struct {
	Store     Store
	Threshold int32
	Cooldown  time.Duration
	Now       func() time.Time

	fails     atomic.Int32
	openUntil atomic.Int64 // unix nanos
}

func NewBreaker(s Store, threshold int, cooldown time.Duration) *Breaker {
	return &Breaker{Store: s, Threshold: int32(threshold), Cooldown: cooldown, Now: time.Now}
}

func (b *Breaker) Open() bool { return b.Now().UnixNano() < b.openUntil.Load() }

func (b *Breaker) Allow(ctx context.Context, key string, cap int, window time.Duration) (bool, error) {
	if b.Open() {
		return false, ErrOpen
	}
	ok, err := b.Store.Allow(ctx, key, cap, window)
	if err != nil {
		if b.fails.Add(1) >= b.Threshold {
			b.openUntil.Store(b.Now().Add(b.Cooldown).UnixNano())
			b.fails.Store(0)
		}
		return false, err
	}
	b.fails.Store(0)
	return ok, nil
}
