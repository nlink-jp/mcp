package wire

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
)

func readAll(t *testing.T, r *Reader) (lines []string, tooLong int) {
	t.Helper()
	for i := 0; i < 1000; i++ {
		line, err := r.Next()
		switch {
		case err == nil:
			lines = append(lines, string(line))
		case errors.Is(err, ErrLineTooLong):
			tooLong++
		case errors.Is(err, io.EOF):
			return lines, tooLong
		default:
			t.Fatalf("unexpected error: %v", err)
		}
	}
	t.Fatal("reader did not reach EOF")
	return nil, 0
}

// Design §3.1 tests.
func TestReader(t *testing.T) {
	const max = 8
	cases := []struct {
		name    string
		in      string
		lines   []string
		tooLong int
	}{
		{"exactly at the cap", "12345678\n", []string{"12345678"}, 0},
		{"one over the cap", "123456789\n", nil, 1},
		{"far over the cap, then a valid line", strings.Repeat("x", 200000) + "\n{}\n", []string{"{}"}, 1},
		{"CRLF", "{}\r\n[1]\r\n", []string{"{}", "[1]"}, 0},
		{"CRLF at the cap", "12345678\r\n", []string{"12345678"}, 0},
		{"empty and blank lines skipped", "\n\n  \t\n{}\n\n", []string{"{}"}, 0},
		{"last line without a newline", "{}\n[2]", []string{"{}", "[2]"}, 0},
		{"over-long last line without a newline", "{}\n123456789", []string{"{}"}, 1},
		{"empty stream", "", nil, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			lines, tooLong := readAll(t, NewReader(strings.NewReader(c.in), max))
			if strings.Join(lines, "|") != strings.Join(c.lines, "|") || tooLong != c.tooLong {
				t.Errorf("got lines %q, tooLong %d; want %q, %d", lines, tooLong, c.lines, c.tooLong)
			}
		})
	}
}

func TestReaderLinesAreTheCallersToKeep(t *testing.T) {
	r := NewReader(strings.NewReader("aaaa\nbbbb\n"), 0)
	a, _ := r.Next()
	b, _ := r.Next()
	if string(a) != "aaaa" || string(b) != "bbbb" {
		t.Errorf("got %q %q", a, b)
	}
}

func TestReaderDefaultCap(t *testing.T) {
	big := strings.Repeat("x", DefaultMaxLine)
	lines, tooLong := readAll(t, NewReader(strings.NewReader(big+"\n"+big+"y\n"), 0))
	if len(lines) != 1 || len(lines[0]) != DefaultMaxLine || tooLong != 1 {
		t.Errorf("got %d lines, tooLong %d", len(lines), tooLong)
	}
}

type errReader struct{ err error }

func (e errReader) Read([]byte) (int, error) { return 0, e.err }

func TestReaderPassesOtherErrors(t *testing.T) {
	want := errors.New("boom")
	if _, err := NewReader(errReader{want}, 0).Next(); !errors.Is(err, want) {
		t.Errorf("got %v", err)
	}
}

func TestWriter(t *testing.T) {
	var buf bytes.Buffer
	w := NewWriter(&buf)
	if err := w.Write([]byte("{\n  \"a\": [1, 2]\n}")); err != nil {
		t.Fatal(err)
	}
	if buf.String() != "{\"a\":[1,2]}\n" {
		t.Errorf("got %q", buf.String())
	}
	if err := w.Write([]byte("{not json")); err == nil {
		t.Error("invalid JSON was accepted")
	}
	if buf.String() != "{\"a\":[1,2]}\n" {
		t.Error("invalid JSON was written")
	}
}

// countingWriter records each Write call.
type countingWriter struct {
	mu    sync.Mutex
	calls [][]byte
}

func (c *countingWriter) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls = append(c.calls, append([]byte(nil), p...))
	return len(p), nil
}

func TestWriterOneWritePerMessageUnderConcurrency(t *testing.T) {
	cw := &countingWriter{}
	w := NewWriter(cw)
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = w.Write([]byte(`{"jsonrpc":"2.0","method":"x","params":{"v":"` + strings.Repeat("z", 5000) + `"}}`))
		}()
	}
	wg.Wait()
	if len(cw.calls) != 50 {
		t.Fatalf("got %d writes", len(cw.calls))
	}
	for _, c := range cw.calls {
		if bytes.Count(c, []byte("\n")) != 1 || c[len(c)-1] != '\n' {
			t.Fatal("a write is not exactly one line")
		}
	}
}

type shortWriter struct{}

func (shortWriter) Write(p []byte) (int, error) { return len(p) - 1, nil }

func TestWriterReportsShortWrite(t *testing.T) {
	if err := NewWriter(shortWriter{}).Write([]byte(`{}`)); !errors.Is(err, io.ErrShortWrite) {
		t.Errorf("got %v", err)
	}
}

// FuzzReader: for any input, no line over the cap is returned, no returned
// line holds a newline, and nothing panics (design §3.1).
func FuzzReader(f *testing.F) {
	f.Add([]byte("{}\n[1]\r\n\n"), 4)
	f.Add([]byte(strings.Repeat("x", 100)+"\nab"), 8)
	f.Add([]byte("\r\r\n\n\r"), 1)
	f.Fuzz(func(t *testing.T, data []byte, max int) {
		if max <= 0 || max > 1<<16 {
			max = 16
		}
		r := NewReader(bytes.NewReader(data), max)
		for i := 0; i < len(data)+2; i++ {
			line, err := r.Next()
			if errors.Is(err, io.EOF) {
				return
			}
			if errors.Is(err, ErrLineTooLong) {
				continue
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if len(line) > max {
				t.Fatalf("line of %d bytes over cap %d", len(line), max)
			}
			if bytes.ContainsAny(line, "\n") {
				t.Fatal("line holds a newline")
			}
		}
		t.Fatal("reader did not reach EOF")
	})
}
