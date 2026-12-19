// Package progress provides an io.Reader wrapper that reports read progress.
package progress

import "io"

// Reader forwards reads from an underlying reader and reports the cumulative
// number of bytes read after each non-empty read.
type Reader struct {
	reader     io.Reader
	sent       int64
	total      int64
	onProgress func(sent, total int64)
}

// NewReader wraps r with progress reporting.
func NewReader(r io.Reader, total int64, onProgress func(sent, total int64)) *Reader {
	return &Reader{reader: r, total: total, onProgress: onProgress}
}

func (r *Reader) Read(p []byte) (int, error) {
	n, err := r.reader.Read(p)
	if n > 0 {
		r.sent += int64(n)
		if r.onProgress != nil {
			r.onProgress(r.sent, r.total)
		}
	}
	return n, err
}
