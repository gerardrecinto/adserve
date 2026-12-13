package ingest

import (
	"context"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type sink struct {
	mu   sync.Mutex
	got  []Frame
	deny uint32
}

func (s *sink) Record(f Frame) bool {
	if f.Campaign == s.deny {
		return false
	}
	s.mu.Lock()
	s.got = append(s.got, f)
	s.mu.Unlock()
	return true
}

func start(t *testing.T, sk Sink, max int) (*Server, string) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{Sink: sk, MaxConns: max, Idle: 2 * time.Second}
	go s.Serve(l)
	t.Cleanup(func() { ctx, c := context.WithTimeout(context.Background(), time.Second); defer c(); s.Shutdown(ctx) })
	return s, l.Addr().String()
}

func TestCodecRoundTripAndRejects(t *testing.T) {
	in := Frame{Type: TypeClick, Campaign: 7, UnixMs: 1_700_000_000_123, User: 99}
	out, err := Decode(Encode(nil, in))
	if err != nil || out != in {
		t.Fatalf("round trip: %+v %v", out, err)
	}
	bad := Encode(nil, in)
	for name, mut := range map[string]func([]byte){
		"magic": func(b []byte) { b[0] = 0 }, "version": func(b []byte) { b[1] = 9 },
		"type": func(b []byte) { b[2] = 7 }, "reserved": func(b []byte) { b[3] = 1 },
	} {
		b := append([]byte(nil), bad...)
		mut(b)
		if _, err := Decode(b); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
	if _, err := Decode(bad[:10]); err == nil {
		t.Error("short frame accepted")
	}
}

func TestAckAndNak(t *testing.T) {
	sk := &sink{deny: 5}
	s, addr := start(t, sk, 8)
	c, _ := net.Dial("tcp", addr)
	defer c.Close()
	c.Write(Encode(nil, Frame{Type: TypeImp, Campaign: 1, User: 1}))
	one := make([]byte, 1)
	io.ReadFull(c, one)
	if one[0] != ACK {
		t.Fatalf("want ACK, got %#x", one[0])
	}
	c.Write(Encode(nil, Frame{Type: TypeImp, Campaign: 5, User: 1})) // unknown campaign
	io.ReadFull(c, one)
	if one[0] != NAK || s.Rejected.Load() != 1 {
		t.Fatalf("want NAK for unknown campaign, got %#x", one[0])
	}
}

func TestBadFrameClosesConnection(t *testing.T) {
	s, addr := start(t, &sink{}, 8)
	c, _ := net.Dial("tcp", addr)
	defer c.Close()
	junk := make([]byte, FrameSize)
	c.Write(junk)
	b, _ := io.ReadAll(c) // server NAKs then closes, so ReadAll returns
	if len(b) != 1 || b[0] != NAK || s.Bad.Load() != 1 {
		t.Fatalf("got %v bad=%d", b, s.Bad.Load())
	}
}

func TestPipelinedFramesAllAcked(t *testing.T) {
	sk := &sink{}
	s, addr := start(t, sk, 8)
	c, _ := net.Dial("tcp", addr)
	defer c.Close()
	const n = 5000
	var wire []byte
	for i := 0; i < n; i++ {
		wire = Encode(wire, Frame{Type: TypeImp, Campaign: 1, User: uint64(i)})
	}
	go c.Write(wire)
	acks := make([]byte, n)
	c.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.ReadFull(c, acks); err != nil {
		t.Fatal(err)
	}
	for i, a := range acks {
		if a != ACK {
			t.Fatalf("ack %d is %#x", i, a)
		}
	}
	if s.Accepted.Load() != n || len(sk.got) != n {
		t.Fatalf("accepted %d recorded %d", s.Accepted.Load(), len(sk.got))
	}
	if sk.got[4999].User != 4999 {
		t.Error("frames were reordered")
	}
}

func TestConnectionLimitReturnsBusy(t *testing.T) {
	s, addr := start(t, &sink{}, 2)
	var held []net.Conn
	for i := 0; i < 2; i++ {
		c, _ := net.Dial("tcp", addr)
		held = append(held, c)
	}
	defer func() {
		for _, c := range held {
			c.Close()
		}
	}()
	time.Sleep(100 * time.Millisecond) // let the server count both
	c, _ := net.Dial("tcp", addr)
	defer c.Close()
	b := make([]byte, 1)
	c.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := io.ReadFull(c, b); err != nil || b[0] != BUSY {
		t.Fatalf("want BUSY, got %v %v", b, err)
	}
	if s.Busy.Load() != 1 {
		t.Errorf("busy count %d", s.Busy.Load())
	}
}

func TestIdleConnectionIsClosed(t *testing.T) {
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	s := &Server{Sink: &sink{}, Idle: 150 * time.Millisecond}
	go s.Serve(l)
	defer s.Shutdown(context.Background())
	c, _ := net.Dial("tcp", l.Addr().String())
	defer c.Close()
	c.SetReadDeadline(time.Now().Add(2 * time.Second))
	start := time.Now()
	if _, err := c.Read(make([]byte, 1)); err != io.EOF || time.Since(start) > time.Second {
		t.Fatalf("idle conn should close quickly with EOF, got %v after %v", err, time.Since(start))
	}
}

func TestShutdownWaitsForConnectionsThenForcesThem(t *testing.T) {
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	s := &Server{Sink: &sink{}, Idle: time.Minute}
	var served atomic.Bool
	go func() { s.Serve(l); served.Store(true) }()
	c, _ := net.Dial("tcp", l.Addr().String())
	defer c.Close()
	time.Sleep(50 * time.Millisecond)
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	if err := s.Shutdown(ctx); err == nil {
		t.Error("an open connection should hold shutdown until the deadline")
	}
	time.Sleep(50 * time.Millisecond)
	if !served.Load() {
		t.Error("Serve should have returned")
	}
	if _, err := net.DialTimeout("tcp", l.Addr().String(), 200*time.Millisecond); err == nil {
		t.Error("listener should be closed")
	}
}
