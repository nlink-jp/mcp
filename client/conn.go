// Package client is the client side of the MCP protocol layer (design §4):
// a Conn that sends and receives one message at a time, the stdio LineConn,
// and the Client that opens a connection — probing with server/discover and
// falling back to initialize as the specification prescribes — and makes
// tools/list and tools/call requests.
//
// Launching, sandboxing and killing the server process stay with the
// consumer; LineConn only receives the streams and the kill function.
package client

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"

	"github.com/nlink-jp/mcp/wire"
)

// Conn sends and receives one message at a time.
type Conn interface {
	// Send writes one message, bounded by ctx. A failure that guarantees the
	// message did not reach the peer wraps ErrNotSent.
	Send(ctx context.Context, msg []byte) error
	// Recv returns the next message: io.EOF at the end, ErrLineTooLong for
	// an over-long line, or another error.
	Recv() ([]byte, error)
	Close() error
}

// ErrNotSent reports a request that never reached the peer, so retrying it
// is safe.
var ErrNotSent = errors.New("mcp: request not sent")

// ErrLineTooLong reports an over-long line from the peer.
var ErrLineTooLong = wire.ErrLineTooLong

// LineOptions bound a LineConn.
type LineOptions struct {
	MaxLine int // default 16 MiB
}

type lineConn struct {
	r     *wire.Reader
	w     io.WriteCloser
	abort func()

	lock    chan struct{} // the write lock, taken with a deadline
	mu      sync.Mutex
	aborted bool
	once    sync.Once
}

// NewLineConn returns the stdio Conn over the child's stdout (r) and stdin
// (w). abort must release a write stuck on w — kill the child, which closes
// the pipe's read end so the Write returns with EPIPE (design §4.1). It is
// called at most once, when a write that has started runs past its deadline.
func NewLineConn(r io.Reader, w io.WriteCloser, abort func(), opts LineOptions) (Conn, error) {
	if abort == nil {
		return nil, errors.New("client: NewLineConn needs an abort function")
	}
	if r == nil || w == nil {
		return nil, errors.New("client: NewLineConn needs both streams")
	}
	c := &lineConn{r: wire.NewEndingReader(r, opts.MaxLine), w: w, abort: abort, lock: make(chan struct{}, 1)}
	return c, nil
}

func (c *lineConn) isAborted() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.aborted
}

func (c *lineConn) doAbort() {
	c.once.Do(func() {
		c.mu.Lock()
		c.aborted = true
		c.mu.Unlock()
		c.abort()
	})
}

// Send writes msg as one line. The deadline is set before the write and
// covers the wait for the write lock as well as the write itself.
func (c *lineConn) Send(ctx context.Context, msg []byte) error {
	if c.isAborted() {
		return fmt.Errorf("%w: the connection was aborted", ErrNotSent)
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("%w: %w", ErrNotSent, err)
	}
	select {
	case c.lock <- struct{}{}:
	case <-ctx.Done():
		// This write never started; the holder of the lock reaches abort by
		// its own deadline.
		return fmt.Errorf("%w: waiting to write: %w", ErrNotSent, ctx.Err())
	}
	if c.isAborted() {
		<-c.lock
		return fmt.Errorf("%w: the connection was aborted", ErrNotSent)
	}
	done := make(chan error, 1) // buffered: the goroutine may outlive this call
	go func() {
		defer func() { <-c.lock }()
		done <- wire.NewWriter(c.w).Write(msg)
	}()
	select {
	case err := <-done:
		if err != nil {
			return fmt.Errorf("%w: %v", ErrNotSent, err)
		}
		return nil
	case <-ctx.Done():
		select {
		case err := <-done: // the write finished as the deadline came
			if err != nil {
				return fmt.Errorf("%w: %v", ErrNotSent, err)
			}
			return nil
		default:
		}
		c.doAbort()
		return fmt.Errorf("%w: the write did not finish in time (the server stopped reading its stdin): %w", ErrNotSent, ctx.Err())
	}
}

func (c *lineConn) Recv() ([]byte, error) { return c.r.Next() }

func (c *lineConn) Close() error { return c.w.Close() }
