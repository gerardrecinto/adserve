package respclient

import (
	"bufio"
	"context"
	"net"
	"os"
	"strings"
	"testing"
	"time"
)

// fake serves canned replies, one per command received.
func fake(t *testing.T, replies ...string) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		c, err := l.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		br := bufio.NewReader(c)
		for _, r := range replies {
			if _, err := read(br); err != nil { // consume the command
				return
			}
			c.Write([]byte(r))
		}
		time.Sleep(50 * time.Millisecond)
	}()
	return l.Addr().String()
}

func TestReplyTypes(t *testing.T) {
	addr := fake(t, "+PONG\r\n", ":42\r\n", "$5\r\nhello\r\n", "$-1\r\n", "*2\r\n:1\r\n$2\r\nhi\r\n", "-ERR boom\r\n")
	c := New(addr, 2, time.Second)
	defer c.Close()
	ctx := context.Background()
	if r, err := c.Do(ctx, "PING"); err != nil || r.Str != "PONG" {
		t.Fatalf("simple: %v %v", r, err)
	}
	if r, _ := c.Do(ctx, "INCR", "k"); r.Int != 42 {
		t.Fatalf("int: %v", r)
	}
	if r, _ := c.Do(ctx, "GET", "k"); r.Str != "hello" {
		t.Fatalf("bulk: %v", r)
	}
	if r, _ := c.Do(ctx, "GET", "missing"); !r.Nil {
		t.Fatalf("nil: %v", r)
	}
	if r, _ := c.Do(ctx, "LRANGE"); len(r.Array) != 2 || r.Array[1].Str != "hi" {
		t.Fatalf("array: %v", r)
	}
	if _, err := c.Do(ctx, "BAD"); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("error reply: %v", err)
	}
}

func TestEncode(t *testing.T) {
	got := string(encode([]string{"SET", "k", "v"}))
	if got != "*3\r\n$3\r\nSET\r\n$1\r\nk\r\n$1\r\nv\r\n" {
		t.Errorf("got %q", got)
	}
}

func TestMalformedAndTimeout(t *testing.T) {
	for _, bad := range []string{"?what\r\n", "$abc\r\n", ":x\r\n", "+no-crlf\n"} {
		c := New(fake(t, bad), 1, time.Second)
		if _, err := c.Do(context.Background(), "PING"); err == nil {
			t.Errorf("%q: expected an error", bad)
		}
		c.Close()
	}
	l, _ := net.Listen("tcp", "127.0.0.1:0") // accepts and never answers
	defer l.Close()
	c := New(l.Addr().String(), 1, 80*time.Millisecond)
	start := time.Now()
	if _, err := c.Do(context.Background(), "PING"); err == nil || time.Since(start) > time.Second {
		t.Errorf("expected a fast timeout, got %v after %v", err, time.Since(start))
	}
}

// Runs against a real Redis when REDIS_ADDR is set (CI starts one).
func TestRealRedis(t *testing.T) {
	addr := os.Getenv("REDIS_ADDR")
	if addr == "" {
		t.Skip("REDIS_ADDR not set")
	}
	c := New(addr, 2, time.Second)
	defer c.Close()
	ctx := context.Background()
	if r, err := c.Do(ctx, "PING"); err != nil || r.Str != "PONG" {
		t.Fatalf("ping: %v %v", r, err)
	}
	_, _ = c.Do(ctx, "DEL", "respclient:test")
	r, err := c.Do(ctx, "INCR", "respclient:test")
	if err != nil || r.Int != 1 {
		t.Fatalf("incr: %v %v", r, err)
	}
}
