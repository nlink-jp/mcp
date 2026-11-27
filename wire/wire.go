// Package wire frames MCP messages on a byte stream: one JSON-RPC message per
// line, with a cap on a line's length (design §3.1). It is shared by the
// server, the client and relays, so the cap and the handling of an over-long
// line are the same everywhere.
package wire

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"sync"
)

// DefaultMaxLine is the line cap used when none is given: 16 MiB, the largest
// cap any in-house implementation used before this module (architecture §4
// decision 12).
const DefaultMaxLine = 16 << 20

// ErrLineTooLong reports a line over the cap. From a Reader made by NewReader
// the line has been read through to its newline and discarded, and the next
// call to Next reads the line after it; from one made by NewEndingReader the
// rest of the line was not read, and every later call returns it again.
var ErrLineTooLong = errors.New("wire: line exceeds the length cap")

// Reader reads one line at a time, up to a cap.
type Reader struct {
	br  *bufio.Reader
	max int
	eof bool
	// ending makes an over-long line end the reading (NewEndingReader);
	// over records that it has.
	ending bool
	over   bool
}

// NewReader returns a Reader over r. A max of zero or less means
// DefaultMaxLine.
func NewReader(r io.Reader, max int) *Reader {
	if max <= 0 {
		max = DefaultMaxLine
	}
	return &Reader{br: bufio.NewReaderSize(r, 64<<10), max: max}
}

// NewEndingReader returns a Reader over r whose reading ends at an over-long
// line: Next returns ErrLineTooLong as soon as a line passes the cap, without
// reading the rest of it, and every later call returns ErrLineTooLong too. It
// reads no more than the cap plus 2 bytes and one buffer fill, so a peer that
// writes without ever writing a newline is seen to end at once. The client's
// LineConn uses it; servers and relays use NewReader (design §3.1). A max of
// zero or less means DefaultMaxLine.
func NewEndingReader(r io.Reader, max int) *Reader {
	rd := NewReader(r, max)
	rd.ending = true
	return rd
}

// Next returns the next non-empty line, without its newline and without a
// trailing carriage return. Lines that are empty or only white space are
// skipped. A last line that ends at EOF without a newline is returned as a
// line. The returned slice is the caller's to keep.
//
// Errors: io.EOF at the end of the stream; ErrLineTooLong for an over-long
// line (reading can continue); any other error from the underlying reader.
func (r *Reader) Next() ([]byte, error) {
	for {
		if r.over {
			return nil, ErrLineTooLong
		}
		if r.eof {
			return nil, io.EOF
		}
		line, err := r.readLine()
		if err != nil {
			return nil, err
		}
		if line == nil {
			continue // empty or blank
		}
		return line, nil
	}
}

// readLine reads one line. It returns (nil, nil) for a blank line.
func (r *Reader) readLine() ([]byte, error) {
	var acc []byte
	tooLong := false
	for {
		chunk, err := r.br.ReadSlice('\n')
		if !tooLong {
			if len(acc)+len(chunk) > r.max+2 { // room for "\r\n" beyond the cap
				if r.ending {
					r.over = true
					return nil, ErrLineTooLong
				}
				tooLong = true
				acc = nil
			} else {
				acc = append(acc, chunk...)
			}
		}
		switch {
		case err == nil:
			// chunk ended with '\n': the line is complete.
		case errors.Is(err, bufio.ErrBufferFull):
			continue
		case errors.Is(err, io.EOF):
			r.eof = true
			if tooLong {
				return nil, ErrLineTooLong
			}
			if len(acc) == 0 {
				return nil, io.EOF
			}
		default:
			return nil, err
		}
		if tooLong {
			return nil, ErrLineTooLong
		}
		acc = bytes.TrimSuffix(acc, []byte("\n"))
		acc = bytes.TrimSuffix(acc, []byte("\r"))
		if len(acc) > r.max {
			if r.ending {
				r.over = true
			}
			return nil, ErrLineTooLong
		}
		if len(bytes.TrimSpace(acc)) == 0 {
			return nil, nil
		}
		return acc, nil
	}
}

// Writer writes one message per line. It is safe for concurrent use; each
// message is written with a single Write call, so lines never interleave.
type Writer struct {
	mu sync.Mutex
	w  io.Writer
}

// NewWriter returns a Writer over w.
func NewWriter(w io.Writer) *Writer { return &Writer{w: w} }

// Write compacts msg, appends a newline and writes the result in one call. A
// msg that is not valid JSON is not written; the error is returned (it is the
// caller's mistake). A short write is reported as io.ErrShortWrite.
func (w *Writer) Write(msg []byte) error {
	var buf bytes.Buffer
	buf.Grow(len(msg) + 1)
	if err := json.Compact(&buf, msg); err != nil {
		return err
	}
	buf.WriteByte('\n')
	w.mu.Lock()
	defer w.mu.Unlock()
	n, err := w.w.Write(buf.Bytes())
	if err == nil && n != buf.Len() {
		err = io.ErrShortWrite
	}
	return err
}
