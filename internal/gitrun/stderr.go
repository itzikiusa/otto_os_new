package gitrun

import "strconv"

// This reproduces Cmd.Output's preexisting stderr presentation only. It does
// not truncate either consumer's stdout or explicitly supplied stderr writer.
type outputStderr struct {
	prefix, suffix []byte
	count          int64
}

func (w *outputStderr) Write(data []byte) (int, error) {
	n := len(data)
	w.count += int64(n)
	const cap = 32 << 10
	if len(w.prefix) < cap {
		take := min(cap-len(w.prefix), len(data))
		w.prefix = append(w.prefix, data[:take]...)
		data = data[take:]
	}
	if len(data) >= cap {
		w.suffix = append(w.suffix[:0], data[len(data)-cap:]...)
	} else if len(data) > 0 {
		overflow := max(0, len(w.suffix)+len(data)-cap)
		copy(w.suffix, w.suffix[overflow:])
		w.suffix = w.suffix[:len(w.suffix)-overflow]
		w.suffix = append(w.suffix, data...)
	}
	return n, nil
}
func (w *outputStderr) Bytes() []byte {
	if w.count == 0 {
		return nil
	}
	out := append([]byte{}, w.prefix...)
	skipped := w.count - int64(len(w.prefix)+len(w.suffix))
	if skipped > 0 {
		out = append(out, []byte("\n... omitting "+strconv.FormatInt(skipped, 10)+" bytes ...\n")...)
	}
	return append(out, w.suffix...)
}
