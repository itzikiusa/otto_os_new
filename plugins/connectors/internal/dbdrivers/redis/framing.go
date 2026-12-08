package redis

import (
	"errors"
	"math"
	"strconv"
	"strings"
	"sync"
)

type limits struct{ bytes, nodes, depth int }

func defaultLimits() limits { return limits{32 * 1024 * 1024, 100000, 64} }

var errBudget = errors.New("Redis response exceeds the receive budget (32 MiB, 100000 values, 64 nesting levels); use GETRANGE or smaller range/SCAN reads and retry. Connection retired; earlier writes may already have applied.")
var errFraming = errors.New("invalid RESP response framing")

type frames struct {
	mu                                   sync.Mutex
	limits                               limits
	bytes, nodes, totalBytes, totalNodes int
	phase                                byte
	kind                                 byte
	number                               []byte
	cr                                   bool
	bulk                                 int
	remaining                            []int
}

func newFrames(l limits) *frames { return &frames{limits: l} }
func (f *frames) resetBudget()   { f.mu.Lock(); defer f.mu.Unlock(); f.totalBytes = 0; f.totalNodes = 0 }
func (f *frames) atBoundary() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.phase == 0 && f.bytes == 0 && len(f.remaining) == 0
}
func (f *frames) charge(n int) error {
	if n > f.limits.bytes-f.bytes || n > f.limits.bytes-f.totalBytes {
		return errBudget
	}
	f.bytes += n
	f.totalBytes += n
	return nil
}
func (f *frames) complete() {
	for len(f.remaining) > 0 {
		last := len(f.remaining) - 1
		f.remaining[last]--
		if f.remaining[last] != 0 {
			f.phase = 0
			return
		}
		f.remaining = f.remaining[:last]
	}
	f.bytes = 0
	f.nodes = 0
	f.phase = 0
}
func (f *frames) accept(input []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for len(input) > 0 {
		if f.phase == 2 {
			n := min(f.bulk, len(input))
			if err := f.charge(n); err != nil {
				return err
			}
			input = input[n:]
			f.bulk -= n
			if f.bulk == 0 {
				f.phase = 3
			}
			continue
		}
		b := input[0]
		input = input[1:]
		if err := f.charge(1); err != nil {
			return err
		}
		switch f.phase {
		case 0:
			f.nodes++
			f.totalNodes++
			if f.nodes > f.limits.nodes || f.totalNodes > f.limits.nodes {
				return errBudget
			}
			if !strings.ContainsRune("+-:,#_($!=*~>%|", rune(b)) {
				return errFraming
			}
			f.kind = b
			f.number = f.number[:0]
			f.cr = false
			f.phase = 1
		case 1:
			if f.cr {
				if b != '\n' {
					return errFraming
				}
				if err := f.line(); err != nil {
					return err
				}
			} else if b == '\r' {
				f.cr = true
			} else {
				if b == '\n' {
					return errFraming
				}
				if strings.ContainsRune("$!=*~>%|", rune(f.kind)) {
					if len(f.number) >= 20 || !(b >= '0' && b <= '9' || b == '-' && len(f.number) == 0) {
						return errFraming
					}
					f.number = append(f.number, b)
				}
			}
		case 3:
			if b != '\r' {
				return errFraming
			}
			f.phase = 4
		case 4:
			if b != '\n' {
				return errFraming
			}
			f.complete()
		}
	}
	return nil
}
func (f *frames) line() error {
	if !strings.ContainsRune("$!=*~>%|", rune(f.kind)) {
		f.complete()
		return nil
	}
	n, err := strconv.ParseInt(string(f.number), 10, 64)
	if err != nil {
		return errFraming
	}
	if n < 0 && strings.ContainsRune("$*~>", rune(f.kind)) {
		f.complete()
		return nil
	}
	if n < 0 {
		return errFraming
	}
	if strings.ContainsRune("$!=", rune(f.kind)) {
		if n > int64(f.limits.bytes-f.totalBytes)-2 {
			return errBudget
		}
		f.bulk = int(n)
		f.phase = 2
		if n == 0 {
			f.phase = 3
		}
		return nil
	}
	children := n
	if f.kind == '%' || f.kind == '|' {
		if n > math.MaxInt64/2 {
			return errBudget
		}
		children = n * 2
		if f.kind == '|' {
			if children == math.MaxInt64 {
				return errBudget
			}
			children++
		}
	}
	if children > int64(f.limits.nodes-f.totalNodes) || len(f.remaining) >= f.limits.depth {
		return errBudget
	}
	if children == 0 {
		f.complete()
	} else {
		f.remaining = append(f.remaining, int(children))
		f.phase = 0
	}
	return nil
}
