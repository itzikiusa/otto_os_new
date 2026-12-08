package k8s

import (
	"bufio"
	"errors"
	"io"
	"math"
	"strings"
)

// The source uses Hyper's chunk state machine, whose extension/trailer limits
// differ from net/http's 4 KiB line reader. Extensions count cumulatively over
// the body; trailer fields have their own strict parser and count/byte limits.
const unixHTTPChunkExtensionsLimit = 16 * 1024
const unixHTTPTrailersLimit = 16 * 1024

type unixHTTPChunkBody struct {
	reader     *bufio.Reader
	remaining  uint64
	afterData  bool
	extensions int
	done       bool
	failure    error
}

func (b *unixHTTPChunkBody) Close() error { return nil }
func (b *unixHTTPChunkBody) byte() (byte, error) {
	c, e := b.reader.ReadByte()
	if e == io.EOF {
		e = io.ErrUnexpectedEOF
	}
	return c, e
}
func (b *unixHTTPChunkBody) expect(c byte) error {
	got, e := b.byte()
	if e != nil {
		return e
	}
	if got != c {
		return errors.New("invalid chunk delimiter")
	}
	return nil
}
func chunkHex(c byte) (uint64, bool) {
	switch {
	case c >= '0' && c <= '9':
		return uint64(c - '0'), true
	case c >= 'a' && c <= 'f':
		return uint64(c - 'a' + 10), true
	case c >= 'A' && c <= 'F':
		return uint64(c - 'A' + 10), true
	}
	return 0, false
}
func (b *unixHTTPChunkBody) size() (uint64, error) {
	c, err := b.byte()
	if err != nil {
		return 0, err
	}
	size, ok := chunkHex(c)
	if !ok {
		return 0, errors.New("invalid chunk size: missing digit")
	}
	state := byte('s')
	for {
		c, err = b.byte()
		if err != nil {
			return 0, err
		}
		switch state {
		case 's':
			if digit, ok := chunkHex(c); ok {
				if size > (math.MaxUint64-digit)/16 {
					return 0, errors.New("invalid chunk size: overflow")
				}
				size = size*16 + digit
				continue
			}
			switch c {
			case ' ', '\t':
				state = 'w'
			case ';':
				state = 'e'
			case '\r':
				if err = b.expect('\n'); err != nil {
					return 0, err
				}
				return size, nil
			default:
				return 0, errors.New("invalid chunk size")
			}
		case 'w':
			switch c {
			case ' ', '\t':
			case ';':
				state = 'e'
			case '\r':
				if err = b.expect('\n'); err != nil {
					return 0, err
				}
				return size, nil
			default:
				return 0, errors.New("invalid chunk size linear white space")
			}
		case 'e':
			switch c {
			case '\r':
				if err = b.expect('\n'); err != nil {
					return 0, err
				}
				return size, nil
			case '\n':
				return 0, errors.New("invalid chunk extension contains newline")
			default:
				b.extensions++
				if b.extensions >= unixHTTPChunkExtensionsLimit {
					return 0, errors.New("chunk extensions over limit")
				}
			}
		}
	}
}
func (b *unixHTTPChunkBody) trailers() error {
	total, count := 0, 0
	for {
		var line []byte
		for {
			c, err := b.byte()
			if err != nil {
				return err
			}
			total++
			if total >= unixHTTPTrailersLimit {
				return errors.New("chunk trailers bytes over limit")
			}
			if c == '\r' {
				if err = b.expect('\n'); err != nil {
					return err
				}
				total++
				if total >= unixHTTPTrailersLimit {
					return errors.New("chunk trailers bytes over limit")
				}
				break
			}
			line = append(line, c)
		}
		if len(line) == 0 {
			return nil
		}
		count++
		if count > unixHTTPMaxHeaders {
			return errors.New("chunk trailers count overflow")
		}
		if line[0] == ' ' || line[0] == '\t' {
			return errors.New("obsolete folded chunk trailer")
		}
		key, value, ok := strings.Cut(string(line), ":")
		value = strings.Trim(value, " \t")
		if !ok || !validProxyHeader(key, value) {
			return errors.New("invalid chunk trailer")
		}
	}
}
func (b *unixHTTPChunkBody) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if b.failure != nil {
		return 0, b.failure
	}
	if b.done {
		return 0, io.EOF
	}
	if b.remaining == 0 {
		if b.afterData {
			if err := b.expect('\r'); err != nil {
				b.failure = err
				return 0, err
			}
			if err := b.expect('\n'); err != nil {
				b.failure = err
				return 0, err
			}
			b.afterData = false
		}
		size, err := b.size()
		if err != nil {
			b.failure = err
			return 0, err
		}
		if size == 0 {
			if err = b.trailers(); err != nil {
				b.failure = err
				return 0, err
			}
			b.done = true
			return 0, io.EOF
		}
		b.remaining = size
	}
	if uint64(len(p)) > b.remaining {
		p = p[:int(b.remaining)]
	}
	n, err := b.reader.Read(p)
	b.remaining -= uint64(n)
	if err == io.EOF {
		err = io.ErrUnexpectedEOF
	}
	if err != nil {
		b.failure = err
	}
	if b.remaining == 0 {
		b.afterData = true
	}
	return n, err
}
