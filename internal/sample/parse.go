package sample

import (
	"bytes"
	"io"
	"os"
	"strconv"
)

// maxFileSize bounds how much of a single kernel file is read, in bytes.
const maxFileSize = 4 << 20

// reader reads small kernel files into a reused buffer. The returned slice
// is only valid until the next call.
type reader struct {
	buf []byte
}

func (r *reader) read(path string) ([]byte, error) {
	return r.readMax(path, maxFileSize)
}

// readMax is read with another bound, which the result may exceed by less
// than one buffer.
func (r *reader) readMax(path string, limit int) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if r.buf == nil {
		r.buf = make([]byte, 0, 4096)
	}
	r.buf = r.buf[:0]
	for {
		if len(r.buf) >= limit {
			return r.buf, nil
		}
		if len(r.buf) == cap(r.buf) {
			r.buf = append(r.buf, 0)[:len(r.buf)]
		}
		n, err := f.Read(r.buf[len(r.buf):cap(r.buf)])
		r.buf = r.buf[:len(r.buf)+n]
		if err == io.EOF {
			return r.buf, nil
		}
		if err != nil {
			return nil, err
		}
	}
}

// nextField splits off the first whitespace-separated field of the line b.
func nextField(b []byte) (field, rest []byte) {
	const space = " \t\r"
	b = bytes.TrimLeft(b, space)
	if i := bytes.IndexAny(b, space); i >= 0 {
		return b[:i], b[i:]
	}
	return b, nil
}

// parseUint parses a decimal number, ignoring surrounding whitespace.
// It rejects anything else, including overflow.
func parseUint(b []byte) (uint64, bool) {
	n, err := strconv.ParseUint(string(bytes.TrimSpace(b)), 10, 64)
	if err != nil {
		return 0, false
	}
	return n, true
}

// parseValue is parseUint with an unknown Value for anything invalid.
func parseValue(b []byte) Value {
	n, ok := parseUint(b)
	return Value{n, ok}
}

// parsePercent parses a decimal fraction from 0 to 100.
func parsePercent(b []byte) (float64, bool) {
	f, err := strconv.ParseFloat(string(b), 64)
	if err != nil || !(f >= 0 && f <= 100) {
		return 0, false
	}
	return f, true
}

// parseLimit parses a cgroup limit file holding a number or "max".
// "max" and garbage both mean no limit (0).
func parseLimit(b []byte) uint64 {
	n, _ := parseUint(b)
	return n
}

// keyedValue returns the value of key in a file with "key value" or
// "key value unit" lines, and whether it was found and numeric.
func keyedValue(data []byte, key string) (uint64, bool) {
	for line := range bytes.SplitSeq(data, []byte("\n")) {
		k, rest := nextField(line)
		if string(k) == key {
			v, _ := nextField(rest)
			return parseUint(v)
		}
	}
	return 0, false
}
