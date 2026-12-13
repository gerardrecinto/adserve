// Package respclient is a minimal Redis client over TCP using the RESP protocol.
// It supports what the ad server needs: a connection pool, per-call deadlines and
// the reply types simple string, error, integer, bulk string and array.
package respclient

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"time"
)

// Reply is one decoded RESP value.
type Reply struct {
	Kind  byte // '+', '-', ':', '$', '*'
	Int   int64
	Str   string
	Array []Reply
	Nil   bool
}

// Err returns the server error text as an error when the reply is a RESP error.
func (r Reply) Err() error {
	if r.Kind == '-' {
		return errors.New(r.Str)
	}
	return nil
}

type conn struct {
	c  net.Conn
	br *bufio.Reader
}

// Client keeps up to size idle connections.
type Client struct {
	addr    string
	timeout time.Duration
	idle    chan *conn
}

func New(addr string, size int, timeout time.Duration) *Client {
	return &Client{addr: addr, timeout: timeout, idle: make(chan *conn, size)}
}

func (c *Client) get(ctx context.Context) (*conn, error) {
	select {
	case cn := <-c.idle:
		return cn, nil
	default:
	}
	d := net.Dialer{Timeout: c.timeout}
	nc, err := d.DialContext(ctx, "tcp", c.addr)
	if err != nil {
		return nil, err
	}
	if t, ok := nc.(*net.TCPConn); ok {
		_ = t.SetNoDelay(true)
	}
	return &conn{c: nc, br: bufio.NewReaderSize(nc, 4096)}, nil
}

func (c *Client) put(cn *conn) {
	select {
	case c.idle <- cn:
	default:
		_ = cn.c.Close()
	}
}

// Do sends one command and returns its reply. A transport error closes the connection.
func (c *Client) Do(ctx context.Context, args ...string) (Reply, error) {
	cn, err := c.get(ctx)
	if err != nil {
		return Reply{}, err
	}
	dl := time.Now().Add(c.timeout)
	if d, ok := ctx.Deadline(); ok && d.Before(dl) {
		dl = d
	}
	_ = cn.c.SetDeadline(dl)
	if _, err = cn.c.Write(encode(args)); err != nil {
		_ = cn.c.Close()
		return Reply{}, err
	}
	rep, err := read(cn.br)
	if err != nil {
		_ = cn.c.Close()
		return Reply{}, err
	}
	c.put(cn)
	return rep, rep.Err()
}

// Close drops the idle connections.
func (c *Client) Close() {
	for {
		select {
		case cn := <-c.idle:
			_ = cn.c.Close()
		default:
			return
		}
	}
}

func encode(args []string) []byte {
	b := make([]byte, 0, 32)
	b = append(b, '*')
	b = strconv.AppendInt(b, int64(len(args)), 10)
	b = append(b, '\r', '\n')
	for _, a := range args {
		b = append(b, '$')
		b = strconv.AppendInt(b, int64(len(a)), 10)
		b = append(b, '\r', '\n')
		b = append(b, a...)
		b = append(b, '\r', '\n')
	}
	return b
}

func readLine(br *bufio.Reader) (string, error) {
	line, err := br.ReadString('\n')
	if err != nil {
		return "", err
	}
	if len(line) < 2 || line[len(line)-2] != '\r' {
		return "", errors.New("resp: line not terminated by CRLF")
	}
	return line[:len(line)-2], nil
}

const maxBulk = 512 << 20

func read(br *bufio.Reader) (Reply, error) {
	line, err := readLine(br)
	if err != nil {
		return Reply{}, err
	}
	if line == "" {
		return Reply{}, errors.New("resp: empty line")
	}
	kind, rest := line[0], line[1:]
	switch kind {
	case '+', '-':
		return Reply{Kind: kind, Str: rest}, nil
	case ':':
		n, err := strconv.ParseInt(rest, 10, 64)
		if err != nil {
			return Reply{}, fmt.Errorf("resp: bad integer %q", rest)
		}
		return Reply{Kind: kind, Int: n}, nil
	case '$':
		n, err := strconv.Atoi(rest)
		if err != nil || n < -1 || n > maxBulk {
			return Reply{}, fmt.Errorf("resp: bad bulk length %q", rest)
		}
		if n == -1 {
			return Reply{Kind: kind, Nil: true}, nil
		}
		buf := make([]byte, n+2)
		if _, err := io.ReadFull(br, buf); err != nil {
			return Reply{}, err
		}
		return Reply{Kind: kind, Str: string(buf[:n])}, nil
	case '*':
		n, err := strconv.Atoi(rest)
		if err != nil || n < -1 || n > 1<<20 {
			return Reply{}, fmt.Errorf("resp: bad array length %q", rest)
		}
		if n == -1 {
			return Reply{Kind: kind, Nil: true}, nil
		}
		out := Reply{Kind: kind, Array: make([]Reply, 0, n)}
		for i := 0; i < n; i++ {
			v, err := read(br)
			if err != nil {
				return Reply{}, err
			}
			out.Array = append(out.Array, v)
		}
		return out, nil
	}
	return Reply{}, fmt.Errorf("resp: unknown type byte %q", kind)
}
