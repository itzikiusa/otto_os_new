package clickhouse

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/sqlutil"
)

const rawExceptionTail = 32 * 1024 // Official complete exception bound is16KiB.

// copyTaggedHTTP retains a bounded tail until HTTP completion and exact source
// exception-envelope validation. It does not buffer an entire artifact.
func copyTaggedHTTP(ctx context.Context, src io.Reader, dst io.Writer, tag string) (uint64, error) {
	if len(tag) != 16 {
		return 0, fmt.Errorf("clickhouse: raw HTTP requires a valid exception tag")
	}
	for _, c := range tag {
		if c < 33 || c > 126 {
			return 0, fmt.Errorf("clickhouse: invalid exception tag")
		}
	}
	var count uint64
	tail := make([]byte, 0, rawExceptionTail+64*1024)
	buffer := make([]byte, 64*1024)
	write := func(p []byte) error {
		if e := ctx.Err(); e != nil {
			return e
		}
		n, e := dst.Write(p)
		count += uint64(n)
		if e == nil && n != len(p) {
			e = io.ErrShortWrite
		}
		return e
	}
	empty := 0
	for {
		if e := ctx.Err(); e != nil {
			return count, e
		}
		n, e := src.Read(buffer)
		if n > 0 {
			empty = 0
			tail = append(tail, buffer[:n]...)
			if extra := len(tail) - rawExceptionTail; extra > 0 {
				if failure := write(tail[:extra]); failure != nil {
					return count, failure
				}
				copy(tail, tail[extra:])
				tail = tail[:len(tail)-extra]
			}
		} else if e == nil {
			empty++
			if empty >= 100 {
				return count, io.ErrNoProgress
			}
		}
		if e != nil {
			if e != io.EOF {
				// ClickHouse may abort HTTP chunking after writing its complete
				// exception envelope. Preserve that verified server failure as
				// well as the transport error, without accepting a partial tag.
				var serverFailure *taggedServerException
				if failure := validateTaggedTail(tail, tag); errors.As(failure, &serverFailure) {
					return count, errors.Join(serverFailure, e)
				}
				return count, e
			}
			if failure := ctx.Err(); failure != nil {
				return count, failure
			}
			if failure := validateTaggedTail(tail, tag); failure != nil {
				return count, failure
			}
			if failure := write(tail); failure != nil {
				return count, failure
			}
			return count, nil
		}
	}
}

type taggedServerException struct{ message string }

func (e *taggedServerException) Error() string { return "clickhouse: " + e.message }

func validateTaggedTail(tail []byte, tag string) error {
	prefix := []byte("\r\n__exception__\r\n" + tag + "\r\n")
	start := bytes.LastIndex(tail, prefix)
	if start < 0 {
		return nil
	}
	suffix := []byte("\r\n__exception__\r\n")
	if !bytes.HasSuffix(tail, suffix) {
		return fmt.Errorf("clickhouse: truncated tagged HTTP exception")
	}
	body := tail[start+len(prefix) : len(tail)-len(suffix)]
	line := bytes.LastIndexByte(body, '\n')
	if line < 0 {
		return fmt.Errorf("clickhouse: malformed tagged HTTP exception")
	}
	message, footer := body[:line+1], string(body[line+1:])
	lengthText, footerTag, ok := strings.Cut(footer, " ")
	length, e := strconv.ParseUint(lengthText, 10, 64)
	if !ok || e != nil || footerTag != tag || length != uint64(len(message)) {
		return fmt.Errorf("clickhouse: invalid tagged HTTP exception length or tag")
	}
	return &taggedServerException{message: strings.TrimSpace(sqlutil.LossyUTF8(message))}
}
