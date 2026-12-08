// Package lsp implements the source language-server registry and pooled stdio
// multiplexer. JSON-RPC payloads remain opaque except routing/lifecycle fields.
package lsp

import (
	"bufio"
	"fmt"
	"io"
	"strconv"
	"strings"
	"unicode/utf8"
)

const MaxHeaderBytes = 8 * 1024
const MaxBodyBytes = 16 * 1024 * 1024

func WriteMessage(w io.Writer, body []byte) error {
	if e := writeAll(w, []byte(fmt.Sprintf("Content-Length: %d\r\n\r\n", len(body)))); e != nil {
		return e
	}
	if e := writeAll(w, body); e != nil {
		return e
	}
	if f, ok := w.(interface{ Flush() error }); ok {
		return f.Flush()
	}
	return nil
}
func ReadMessage(r *bufio.Reader) ([]byte, error) {
	used := 0
	length := -1
	for {
		var line []byte
		for {
			part, e := r.ReadSlice('\n')
			used += len(part)
			if used > MaxHeaderBytes {
				return nil, fmt.Errorf("LSP headers exceed 8 KiB")
			}
			line = append(line, part...)
			if e == bufio.ErrBufferFull {
				continue
			}
			if e != nil {
				if e == io.EOF {
					if used == 0 {
						return nil, io.EOF
					}
					return nil, io.ErrUnexpectedEOF
				}
				return nil, e
			}
			break
		}
		if !utf8.Valid(line) {
			return nil, fmt.Errorf("invalid LSP header encoding")
		}
		text := strings.TrimRight(string(line), "\r\n")
		if text == "" {
			break
		}
		name, value, ok := strings.Cut(text, ":")
		if ok && asciiEqualFold(name, "Content-Length") {
			if length >= 0 {
				return nil, fmt.Errorf("duplicate LSP Content-Length")
			}
			value = strings.TrimSpace(value)
			unsigned := value
			if strings.HasPrefix(unsigned, "+") {
				unsigned = unsigned[1:]
			}
			n, e := strconv.ParseUint(unsigned, 10, 64)
			if e != nil {
				return nil, fmt.Errorf("invalid LSP Content-Length")
			}
			if n > MaxBodyBytes {
				return nil, fmt.Errorf("LSP message exceeds 16 MiB")
			}
			length = int(n)
		}
	}
	if length < 0 {
		return nil, fmt.Errorf("LSP message missing Content-Length header")
	}
	body := make([]byte, length)
	_, e := io.ReadFull(r, body)
	if e == io.EOF && length > 0 {
		e = io.ErrUnexpectedEOF
	}
	return body, e
}

func writeAll(w io.Writer, b []byte) error {
	for len(b) > 0 {
		n, e := w.Write(b)
		if e != nil {
			return e
		}
		if n <= 0 || n > len(b) {
			return io.ErrShortWrite
		}
		b = b[n:]
	}
	return nil
}

func asciiEqualFold(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range len(a) {
		x, y := a[i], b[i]
		if x >= 'A' && x <= 'Z' {
			x += 32
		}
		if y >= 'A' && y <= 'Z' {
			y += 32
		}
		if x != y {
			return false
		}
	}
	return true
}
