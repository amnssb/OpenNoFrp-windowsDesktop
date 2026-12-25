// Package netrelay relays TCP connections and yamux streams with half-close support.
package netrelay

import (
	"context"
	"errors"
	"io"
	"net"
	"sync"
	"time"

	"github.com/hashicorp/yamux"
)

var bufferPool = sync.Pool{
	New: func() any {
		b := make([]byte, 32*1024)
		return &b
	},
}

// CloseWrite sends EOF without discarding data still arriving in the reverse direction.
func CloseWrite(c net.Conn) error {
	if cw, ok := c.(interface{ CloseWrite() error }); ok {
		return cw.CloseWrite()
	}
	// In yamux, Close sends FIN while leaving the receive side available.
	if stream, ok := c.(*yamux.Stream); ok {
		return stream.Close()
	}
	return errors.New("connection does not support half-close")
}

// countingWriter wraps an io.Writer to report bytes written per chunk.
// Deliberately implements only io.Writer (not io.ReaderFrom) so io.CopyBuffer
// drives chunked writes and reports real-time progress without bypassing counting.
type countingWriter struct {
	w       io.Writer
	onWrite func(uint64)
}

func (c *countingWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	if n > 0 && c.onWrite != nil {
		c.onWrite(uint64(n))
	}
	return n, err
}

// Relay forwards both directions. An error cancels both copies; EOF only closes
// the corresponding write side so the peer can finish its response.
func Relay(a, b net.Conn) error {
	return RelayWithCounter(a, b, nil)
}

// RelayWithCounter forwards both directions with half-close semantics while
// reporting incremental byte counts transferred from a->b and b->a on each chunk.
// onBytes may be invoked concurrently from both relay directions; callers must
// synchronize updates (for example via atomic counters).
func RelayWithCounter(a, b net.Conn, onBytes func(aToB, bToA uint64)) error {
	defer a.Close()
	defer b.Close()
	stop := func() {
		// yamux Close alone is a half-close; deadlines also wake blocked readers.
		_ = a.SetDeadline(time.Now())
		_ = b.SetDeadline(time.Now())
		_ = a.Close()
		_ = b.Close()
	}
	done := make(chan error, 2)
	copyDirection := func(dst, src net.Conn, report func(uint64)) {
		bufPtr := bufferPool.Get().(*[]byte)
		defer bufferPool.Put(bufPtr)
		var writer io.Writer = dst
		if report != nil {
			writer = &countingWriter{w: dst, onWrite: report}
		}
		_, err := io.CopyBuffer(writer, src, *bufPtr)
		if err == nil {
			err = CloseWrite(dst)
		}
		if err != nil {
			stop()
		}
		done <- err
	}

	var reportAToB, reportBToA func(uint64)
	if onBytes != nil {
		reportAToB = func(n uint64) { onBytes(n, 0) }
		reportBToA = func(n uint64) { onBytes(0, n) }
	}
	go copyDirection(a, b, reportBToA)
	go copyDirection(b, a, reportAToB)
	first, second := <-done, <-done
	if first != nil {
		return first
	}
	return second
}

// RelayContext forwards both directions with context cancellation support.
func RelayContext(ctx context.Context, a, b net.Conn) error {
	stop := context.AfterFunc(ctx, func() {
		_ = a.SetDeadline(time.Now())
		_ = b.SetDeadline(time.Now())
		_ = a.Close()
		_ = b.Close()
	})
	defer stop()
	return Relay(a, b)
}
