package sourcetemp

// confstrDefault mirrors Rust's Darwin helper: initial 64-byte hint, retry a
// truncated result, exclude the terminating NUL, and fall back to /tmp on zero.
// The callback is a private syscall seam; it may not retain the supplied buffer.
func confstrDefault(query func([]byte) uint64) string {
	capacity := 64
	for {
		buf := make([]byte, capacity)
		needed := query(buf)
		if needed == 0 {
			return "/tmp"
		}
		if needed > uint64(len(buf)) {
			next := uint64(capacity) * 2
			if next < needed {
				next = needed
			}
			if next > uint64(^uint(0)>>1) {
				panic("confstr capacity overflow")
			}
			capacity = int(next)
			continue
		}
		if buf[int(needed)-1] != 0 {
			panic("confstr provided a string which was not NUL-terminated")
		}
		return string(buf[:int(needed)-1])
	}
}
