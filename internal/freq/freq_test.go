package freq

import (
	"context"
	"errors"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gerardrecinto/adserve/internal/respclient"
)

var ctx = context.Background()

func TestMemoryCapAndWindow(t *testing.T) {
	m := NewMemory()
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	m.Now = func() time.Time { return now }
	k := Key(1, 42)
	for i := 0; i < 3; i++ {
		if ok, _ := m.Allow(ctx, k, 3, time.Hour); !ok {
			t.Fatalf("impression %d should be allowed", i+1)
		}
	}
	if ok, _ := m.Allow(ctx, k, 3, time.Hour); ok {
		t.Fatal("fourth impression must be blocked")
	}
	if ok, _ := m.Allow(ctx, Key(1, 43), 3, time.Hour); !ok {
		t.Fatal("another user has their own count")
	}
	now = now.Add(61 * time.Minute)
	if ok, _ := m.Allow(ctx, k, 3, time.Hour); !ok {
		t.Fatal("the window passed, the count must reset")
	}
}

func TestMemoryNeverExceedsCapUnderContention(t *testing.T) {
	m := NewMemory()
	var allowed atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 64; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				if ok, _ := m.Allow(ctx, "hot", 500, time.Hour); ok {
					allowed.Add(1)
				}
			}
		}()
	}
	wg.Wait()
	if allowed.Load() != 500 {
		t.Fatalf("allowed %d, want exactly 500", allowed.Load())
	}
}

type flaky struct {
	calls atomic.Int32
	err   error
}

func (f *flaky) Allow(context.Context, string, int, time.Duration) (bool, error) {
	f.calls.Add(1)
	return true, f.err
}

func TestBreakerOpensAndRecovers(t *testing.T) {
	f := &flaky{err: errors.New("down")}
	b := NewBreaker(f, 3, 2*time.Second)
	now := time.Now()
	b.Now = func() time.Time { return now }
	for i := 0; i < 3; i++ {
		if _, err := b.Allow(ctx, "k", 1, time.Hour); err == nil {
			t.Fatal("expected the store error")
		}
	}
	if !b.Open() {
		t.Fatal("breaker should be open after 3 failures")
	}
	before := f.calls.Load()
	if _, err := b.Allow(ctx, "k", 1, time.Hour); !errors.Is(err, ErrOpen) || f.calls.Load() != before {
		t.Fatal("an open breaker must not call the store")
	}
	now = now.Add(3 * time.Second)
	f.err = nil
	if ok, err := b.Allow(ctx, "k", 1, time.Hour); err != nil || !ok || b.Open() {
		t.Fatalf("breaker should have closed: %v %v", ok, err)
	}
}

func TestRedisStoreSendsAtomicScript(t *testing.T) {
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	defer l.Close()
	got := make(chan string, 1)
	go func() {
		c, _ := l.Accept()
		defer c.Close()
		buf := make([]byte, 2048)
		n, _ := c.Read(buf)
		got <- string(buf[:n])
		c.Write([]byte(":1\r\n"))
	}()
	r := Redis{C: respclient.New(l.Addr().String(), 1, time.Second)}
	ok, err := r.Allow(ctx, "f:1:z", 3, 90*time.Minute)
	if err != nil || !ok {
		t.Fatalf("allow: %v %v", ok, err)
	}
	cmd := <-got
	for _, want := range []string{"EVAL", "INCR", "f:1:z", "5400"} {
		if !contains(cmd, want) {
			t.Errorf("command missing %q: %q", want, cmd)
		}
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

// Real Redis: the cap holds across two clients, which is the point of sharing the store.
func TestRealRedisSharedCap(t *testing.T) {
	addr := os.Getenv("REDIS_ADDR")
	if addr == "" {
		t.Skip("REDIS_ADDR not set")
	}
	a := Redis{C: respclient.New(addr, 2, time.Second)}
	b := Redis{C: respclient.New(addr, 2, time.Second)}
	key := Key(9, uint64(time.Now().UnixNano()))
	allowed := 0
	for i := 0; i < 6; i++ {
		s := a
		if i%2 == 1 {
			s = b
		}
		if ok, err := s.Allow(ctx, key, 4, time.Minute); err != nil {
			t.Fatal(err)
		} else if ok {
			allowed++
		}
	}
	if allowed != 4 {
		t.Fatalf("allowed %d across two clients, want 4", allowed)
	}
}
