package locallsp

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
	length, err := readMessageLength(r, MaxBodyBytes)
	if err != nil {
		return nil, err
	}
	body := make([]byte, length)
	_, err = io.ReadFull(r, body)
	if err == io.EOF && length > 0 {
		err = io.ErrUnexpectedEOF
	}
	return body, err
}

// RelayMessages validates standard LSP framing and streams the original bodies
// without decoding JSON or allocating memory proportional to a declared length.
func RelayMessages(w io.Writer, r *bufio.Reader, maxBodyBytes uint64) error {
	for {
		length, err := readMessageLength(r, maxBodyBytes)
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if err := writeAll(w, []byte(fmt.Sprintf("Content-Length: %d\r\n\r\n", length))); err != nil {
			return err
		}
		if _, err := io.CopyN(w, r, int64(length)); err != nil {
			if err == io.EOF {
				return io.ErrUnexpectedEOF
			}
			return err
		}
	}
}

func readMessageLength(r *bufio.Reader, maxBodyBytes uint64) (int, error) {
	used, leadingBlankBytes := 0, 0
	length := -1
	for {
		var line []byte
		for {
			part, e := r.ReadSlice('\n')
			used += len(part)
			if used > MaxHeaderBytes {
				return 0, fmt.Errorf("LSP headers exceed 8 KiB")
			}
			line = append(line, part...)
			if e == bufio.ErrBufferFull {
				continue
			}
			if e != nil {
				if e == io.EOF {
					if used == 0 {
						return 0, io.EOF
					}
					return 0, io.ErrUnexpectedEOF
				}
				return 0, e
			}
			break
		}
		if !utf8.Valid(line) {
			return 0, fmt.Errorf("invalid LSP header encoding")
		}
		text := strings.TrimRight(string(line), "\r\n")
		if text == "" {
			if length < 0 && used == len(line) {
				leadingBlankBytes += used
				if leadingBlankBytes > MaxHeaderBytes {
					return 0, fmt.Errorf("LSP leading blank lines exceed 8 KiB")
				}
				used = 0
				continue
			}
			break
		}
		name, value, ok := strings.Cut(text, ":")
		if !ok {
			return 0, fmt.Errorf("malformed LSP header line")
		}
		if asciiEqualFold(strings.TrimSpace(name), "Content-Length") {
			if length >= 0 {
				return 0, fmt.Errorf("duplicate LSP Content-Length")
			}
			value = strings.TrimSpace(value)
			unsigned := value
			if strings.HasPrefix(unsigned, "+") {
				unsigned = unsigned[1:]
			}
			n, e := strconv.ParseUint(unsigned, 10, 64)
			if e != nil {
				return 0, fmt.Errorf("invalid LSP Content-Length")
			}
			if n > maxBodyBytes {
				if maxBodyBytes == MaxBodyBytes {
					return 0, fmt.Errorf("LSP message exceeds 16 MiB")
				}
				return 0, fmt.Errorf("LSP message exceeds %d bytes", maxBodyBytes)
			}
			length = int(n)
		}
	}
	if length < 0 {
		return 0, fmt.Errorf("LSP message missing Content-Length header")
	}
	return length, nil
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
