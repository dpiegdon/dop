package sample

import (
	"bytes"
	"io"
	"os"
)

// maxFileSize bounds how much of a single kernel file is read, so a broken
// or hostile fake tree cannot make the sampler allocate without limit.
const maxFileSize = 4 << 20

// reader reads small kernel files into a reused buffer. The returned slice
// is only valid until the next call.
type reader struct {
	buf []byte
}

func (r *reader) read(path string) ([]byte, error) {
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
		if len(r.buf) == cap(r.buf) {
			if len(r.buf) >= maxFileSize {
				return r.buf, nil
			}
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

// nextLine splits b at the first newline.
func nextLine(b []byte) (line, rest []byte) {
	if i := bytes.IndexByte(b, '\n'); i >= 0 {
		return b[:i], b[i+1:]
	}
	return b, nil
}

func isSpace(c byte) bool { return c == ' ' || c == '\t' || c == '\r' }

// nextField returns the first whitespace-separated field of b.
func nextField(b []byte) (field, rest []byte) {
	i := 0
	for i < len(b) && isSpace(b[i]) {
		i++
	}
	j := i
	for j < len(b) && !isSpace(b[j]) {
		j++
	}
	return b[i:j], b[j:]
}

// parseUint parses a decimal number, ignoring surrounding whitespace.
// It rejects anything else, including overflow.
func parseUint(b []byte) (uint64, bool) {
	b = bytes.TrimSpace(b)
	if len(b) == 0 {
		return 0, false
	}
	var n uint64
	for _, c := range b {
		if c < '0' || c > '9' {
			return 0, false
		}
		d := uint64(c - '0')
		if n > (^uint64(0)-d)/10 {
			return 0, false
		}
		n = n*10 + d
	}
	return n, true
}

// parseLimit parses a cgroup limit file holding a number or "max".
// "max" and garbage both mean no limit (0).
func parseLimit(b []byte) uint64 {
	n, _ := parseUint(b)
	return n
}

// keyedValue returns the value of key in a flat-keyed file
// ("key value" per line), and whether it was found and numeric.
func keyedValue(data []byte, key string) (uint64, bool) {
	for len(data) > 0 {
		var line []byte
		line, data = nextLine(data)
		k, rest := nextField(line)
		if string(k) == key {
			return parseUint(rest)
		}
	}
	return 0, false
}
