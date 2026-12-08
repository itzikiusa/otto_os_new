package mcpstdio

import (
	"bufio"
	"io"
)

const toolsMaxLineBytes = 8 * 1024 * 1024

type boundedLine uint8

const (
	boundedReady boundedLine = iota
	boundedTooLong
	boundedEOF
)

// readBoundedLine keeps at most max bytes, counts the newline, and consumes an
// oversized line completely before the next request. UTF8 is checked by the
// actor after framing, as source; bytes are not replaced during this boundary.
func readBoundedLine(reader *bufio.Reader, buffer *[]byte, max int) (boundedLine, error) {
	*buffer = (*buffer)[:0]
	any, tooLong := false, false
	for {
		fragment, err := reader.ReadSlice('\n')
		if len(fragment) > 0 {
			any = true
			if !tooLong {
				if len(*buffer)+len(fragment) > max {
					tooLong = true
					*buffer = nil
				} else {
					*buffer = append(*buffer, fragment...)
				}
			}
		}
		switch err {
		case nil:
			if tooLong {
				return boundedTooLong, nil
			}
			return boundedReady, nil
		case bufio.ErrBufferFull:
			continue
		case io.EOF:
			if !any {
				return boundedEOF, nil
			}
			if tooLong {
				return boundedTooLong, nil
			}
			return boundedReady, nil
		default:
			return boundedEOF, err
		}
	}
}
