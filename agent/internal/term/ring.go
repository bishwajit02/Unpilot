package term

// Ring is a fixed-size byte ring that remembers the absolute stream offset of
// everything written to it, so a reconnecting client can ask for "everything
// after offset N" (ARCHITECTURE.md §3.5, 256 KB per PTY).
type Ring struct {
	buf   []byte
	total uint64 // bytes ever written
}

func NewRing(size int) *Ring { return &Ring{buf: make([]byte, size)} }

// Total is the absolute offset of the end of the stream.
func (r *Ring) Total() uint64 { return r.total }

func (r *Ring) Write(p []byte) {
	n := len(r.buf)
	if len(p) >= n {
		copy(r.buf, p[len(p)-n:])
		r.total += uint64(len(p))
		// Re-align so that buf[total % n] is the oldest byte.
		start := int(r.total % uint64(n))
		rotated := make([]byte, n)
		copy(rotated[start:], r.buf[:n-start])
		copy(rotated[:start], r.buf[n-start:])
		r.buf = rotated
		return
	}
	pos := int(r.total % uint64(n))
	c := copy(r.buf[pos:], p)
	if c < len(p) {
		copy(r.buf, p[c:])
	}
	r.total += uint64(len(p))
}

// Since returns the bytes after absolute offset from. If from is older than
// what the ring holds, it returns everything still held and truncated=true.
func (r *Ring) Since(from uint64) (data []byte, truncated bool) {
	n := uint64(len(r.buf))
	if from >= r.total {
		return nil, false
	}
	oldest := uint64(0)
	if r.total > n {
		oldest = r.total - n
	}
	if from < oldest {
		from = oldest
		truncated = true
	}
	length := r.total - from
	out := make([]byte, length)
	start := from % n
	c := copy(out, r.buf[start:])
	if uint64(c) < length {
		copy(out[c:], r.buf[:length-uint64(c)])
	}
	return out, truncated
}
