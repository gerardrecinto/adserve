// Package ingest is a TCP server for impression beacons with a fixed 24 byte binary frame.
//
//	byte  0      magic 0xAD
//	byte  1      version 1
//	byte  2      type: 1 impression, 2 click
//	byte  3      reserved, 0
//	bytes 4..7   campaign id, big endian
//	bytes 8..15  unix milliseconds, big endian
//	bytes 16..23 user id, big endian
//
// The server answers every frame with one byte: ACK, NAK for a bad frame or unknown
// campaign. A connection past the limit gets BUSY and is closed. Acks are batched, so a
// client that pipelines frames gets its acks in few writes.
package ingest

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

const (
	FrameSize = 24
	Magic     = 0xAD
	Version   = 1
	TypeImp   = 1
	TypeClick = 2

	ACK  = 0x06
	NAK  = 0x15
	BUSY = 0x13
)

// Frame is one decoded beacon.
type Frame struct {
	Type     byte
	Campaign uint32
	UnixMs   uint64
	User     uint64
}

var ErrBadFrame = errors.New("ingest: bad frame")

func Encode(dst []byte, f Frame) []byte {
	var b [FrameSize]byte
	b[0], b[1], b[2] = Magic, Version, f.Type
	binary.BigEndian.PutUint32(b[4:], f.Campaign)
	binary.BigEndian.PutUint64(b[8:], f.UnixMs)
	binary.BigEndian.PutUint64(b[16:], f.User)
	return append(dst, b[:]...)
}

func Decode(b []byte) (Frame, error) {
	if len(b) != FrameSize || b[0] != Magic || b[1] != Version || b[3] != 0 || (b[2] != TypeImp && b[2] != TypeClick) {
		return Frame{}, ErrBadFrame
	}
	return Frame{Type: b[2], Campaign: binary.BigEndian.Uint32(b[4:]), UnixMs: binary.BigEndian.Uint64(b[8:]), User: binary.BigEndian.Uint64(b[16:])}, nil
}

// Sink receives accepted frames. It reports false for an unknown campaign.
type Sink interface{ Record(f Frame) bool }

// Server accepts beacon connections.
type Server struct {
	Sink     Sink
	MaxConns int
	Idle     time.Duration // close a connection silent for this long

	Accepted, Rejected, Bad, Busy atomic.Uint64

	sem  chan struct{}
	mu   sync.Mutex
	l    net.Listener
	conn map[net.Conn]struct{}
	wg   sync.WaitGroup
}

func (s *Server) init() {
	if s.MaxConns <= 0 {
		s.MaxConns = 1024
	}
	if s.Idle <= 0 {
		s.Idle = 30 * time.Second
	}
	s.sem = make(chan struct{}, s.MaxConns)
	s.conn = map[net.Conn]struct{}{}
}

// Serve blocks until the listener closes.
func (s *Server) Serve(l net.Listener) error {
	s.mu.Lock()
	s.init()
	s.l = l
	s.mu.Unlock()
	for {
		c, err := l.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return nil
			}
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				continue
			}
			return err
		}
		select {
		case s.sem <- struct{}{}:
		default:
			s.Busy.Add(1)
			_ = c.SetWriteDeadline(time.Now().Add(100 * time.Millisecond))
			_, _ = c.Write([]byte{BUSY})
			_ = c.Close()
			continue
		}
		s.mu.Lock()
		s.conn[c] = struct{}{}
		s.mu.Unlock()
		s.wg.Add(1)
		go s.handle(c)
	}
}

func (s *Server) handle(c net.Conn) {
	defer func() {
		s.mu.Lock()
		delete(s.conn, c)
		s.mu.Unlock()
		_ = c.Close()
		<-s.sem
		s.wg.Done()
	}()
	if t, ok := c.(*net.TCPConn); ok {
		_ = t.SetNoDelay(true)
	}
	br := bufio.NewReaderSize(c, 16*FrameSize)
	bw := bufio.NewWriterSize(c, 4096)
	var buf [FrameSize]byte
	for {
		_ = c.SetReadDeadline(time.Now().Add(s.Idle))
		if _, err := io.ReadFull(br, buf[:]); err != nil {
			_ = bw.Flush()
			return
		}
		f, err := Decode(buf[:])
		switch {
		case err != nil:
			s.Bad.Add(1)
			_ = bw.WriteByte(NAK)
			_ = c.SetWriteDeadline(time.Now().Add(time.Second))
			_ = bw.Flush()
			return // framing is lost after a bad frame, so close
		case !s.Sink.Record(f):
			s.Rejected.Add(1)
			_ = bw.WriteByte(NAK)
		default:
			s.Accepted.Add(1)
			_ = bw.WriteByte(ACK)
		}
		if br.Buffered() == 0 { // nothing else waiting: send the batch of acks
			_ = c.SetWriteDeadline(time.Now().Add(time.Second))
			if bw.Flush() != nil {
				return
			}
		}
	}
}

// Shutdown stops accepting, then waits for open connections to finish or ctx to end.
// Connections still open at the deadline are closed.
func (s *Server) Shutdown(ctx context.Context) error {
	s.mu.Lock()
	if s.l != nil {
		_ = s.l.Close()
	}
	s.mu.Unlock()
	done := make(chan struct{})
	go func() { s.wg.Wait(); close(done) }()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		s.mu.Lock()
		for c := range s.conn {
			_ = c.Close()
		}
		s.mu.Unlock()
		<-done
		return ctx.Err()
	}
}
