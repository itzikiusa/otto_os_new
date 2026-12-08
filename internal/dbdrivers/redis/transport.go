package redis

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

// value preserves ordered RESP maps, attributes, raw binary and nested server
// errors. Go-keyed maps would discard order and cannot represent aggregate keys.
type value struct {
	kind  byte
	text  []byte
	items []value
	data  *value
}

func (v value) unwrap() value {
	for v.kind == '|' && v.data != nil {
		v = *v.data
	}
	return v
}

type boundedConn struct {
	net.Conn
	frames *frames
}

func (c *boundedConn) Read(out []byte) (int, error) {
	if len(out) == 0 {
		return 0, nil
	}
	var scratch [8192]byte
	n, e := c.Conn.Read(scratch[:min(len(out), len(scratch))])
	if n > 0 {
		if invalid := c.frames.accept(scratch[:n]); invalid != nil {
			return 0, invalid
		}
		copy(out, scratch[:n])
	}
	return n, e
}

// connection serializes entire operations, not individual pipeline commands.
// A failed/interrupted operation closes the socket. No command is replayed.
type reply struct {
	value value
	err   error
}
type connection struct {
	wire       *boundedConn
	reader     *bufio.Reader
	gate       chan struct{}
	dead       atomic.Bool
	timeout    time.Duration
	gateWait   time.Duration
	failureMu  sync.Mutex
	failureErr error
	replies    chan reply
	done       chan struct{}
}

func fromStream(ctx context.Context, stream net.Conn, user, password string, db int64, l limits, timeout time.Duration) (*connection, error) {
	c := &connection{wire: &boundedConn{stream, newFrames(l)}, gate: make(chan struct{}, 1), timeout: timeout, gateWait: 30 * time.Second, replies: make(chan reply, 1), done: make(chan struct{})}
	c.reader = bufio.NewReader(c.wire)
	go c.readReplies()
	for attempt := 0; attempt < 2; attempt++ {
		commands := [][][]byte{}
		if password != "" {
			if user != "" && attempt == 0 {
				commands = append(commands, command("AUTH", user, password))
			} else {
				commands = append(commands, command("AUTH", password))
			}
		}
		selectIndex := -1
		if db != 0 {
			selectIndex = len(commands)
			commands = append(commands, command("SELECT", strconv.FormatInt(db, 10)))
		}
		// Exact pinned source annotations are optional server metadata. Their errors
		// must never prevent connection to older Redis or restricted ACL profiles.
		commands = append(commands, command("CLIENT", "SETINFO", "LIB-NAME", "redis-rs"), command("CLIENT", "SETINFO", "LIB-VER", "1.7.1"))
		values, e := c.pipeline(ctx, commands)
		if e != nil {
			c.close()
			return nil, e
		}
		if password != "" {
			auth := values[0]
			if auth.kind == '-' || auth.kind == '!' {
				_, detail, hasDetail := strings.Cut(string(auth.text), " ")
				if hasDetail && strings.Contains(detail, "wrong number of arguments for 'auth' command") {
					if attempt == 0 {
						continue
					}
					// Pinned redis-rs ignores a repeated ShouldRetryWithoutUsername result.
					return c, nil
				}
				c.close()
				return nil, errors.New("Password authentication failed - AuthenticationFailed")
			}
			if auth.kind != '+' || string(auth.text) != "OK" {
				c.close()
				return nil, errors.New("Redis server refused to authenticate, returns Ok() != Value::Okay - Server(ResponseError)")
			}
		}
		if selectIndex >= 0 {
			selected := values[selectIndex]
			if selected.kind == '-' || selected.kind == '!' {
				message := "Redis server refused to switch database - Server(ResponseError)"
				if _, detail, ok := strings.Cut(string(selected.text), " "); ok {
					message += ": " + detail
				}
				c.close()
				return nil, errors.New(message)
			}
		}
		return c, nil
	}
	c.close()
	return nil, errors.New("Password authentication failed - AuthenticationFailed")
}
func command(parts ...string) [][]byte {
	p := make([][]byte, len(parts))
	for i, s := range parts {
		p[i] = []byte(s)
	}
	return p
}
func (c *connection) alive() bool { return !c.dead.Load() }
func (c *connection) close() {
	if !c.dead.Swap(true) {
		close(c.done)
		c.wire.Close()
	}
}
func (c *connection) fail(err error) {
	c.failureMu.Lock()
	if c.failureErr == nil {
		c.failureErr = err
	}
	c.failureMu.Unlock()
	c.close()
}
func (c *connection) readReplies() {
	for {
		v, e := decode(c.reader)
		if e != nil {
			c.fail(e)
			return
		}
		select {
		case c.replies <- reply{value: v}:
		case <-c.done:
			return
		}
	}
}
func (c *connection) receive() (value, error) {
	// A complete reply wins over the EOF following it. The socket is nevertheless
	// already retired for the next cache acquisition when that EOF was observed.
	select {
	case r := <-c.replies:
		return r.value, r.err
	default:
	}
	select {
	case r := <-c.replies:
		return r.value, r.err
	case <-c.done:
		select {
		case r := <-c.replies:
			return r.value, r.err
		default:
			return value{}, c.failure()
		}
	}
}
func (c *connection) pipeline(ctx context.Context, commands [][][]byte) (out []value, err error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	timer := time.NewTimer(c.gateWait)
	defer timer.Stop()
	select {
	case c.gate <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-timer.C:
		return nil, errors.New("Redis request timed out waiting for the cached connection")
	}
	defer func() { <-c.gate }()
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	if !c.alive() {
		return nil, errors.New("Redis connection retired; retry to reconnect")
	}
	stop := context.AfterFunc(ctx, c.close)
	defer func() {
		if !stop() && ctx.Err() != nil {
			err = ctx.Err()
		}
		if err != nil {
			c.fail(err)
		} else {
			_ = c.wire.SetDeadline(time.Time{})
		}
	}()
	deadline := time.Time{}
	if c.timeout > 0 {
		deadline = time.Now().Add(c.timeout)
	}
	if d, ok := ctx.Deadline(); ok && (deadline.IsZero() || d.Before(deadline)) {
		deadline = d
	}
	if err = c.wire.SetDeadline(deadline); err != nil {
		return nil, err
	}
	c.wire.frames.resetBudget()
	var wire bytes.Buffer
	for _, parts := range commands {
		fmt.Fprintf(&wire, "*%d\r\n", len(parts))
		for _, part := range parts {
			fmt.Fprintf(&wire, "$%d\r\n", len(part))
			wire.Write(part)
			wire.WriteString("\r\n")
		}
	}
	// Reading while writing avoids deadlock when a large pipeline fills both
	// peers' buffers. Exactly one writer is admitted, joined before gate release.
	written := make(chan error, 1)
	go func() {
		for wire.Len() > 0 {
			n, e := c.wire.Write(wire.Bytes())
			if e != nil {
				c.fail(e)
				written <- e
				return
			}
			if n == 0 {
				c.fail(io.ErrShortWrite)
				written <- io.ErrShortWrite
				return
			}
			wire.Next(n)
		}
		written <- nil
	}()
	out = make([]value, 0, len(commands))
	for range commands {
		v, e := c.receive()
		if e != nil {
			c.close()
			<-written
			return nil, e
		}
		out = append(out, v)
	}
	if e := <-written; e != nil {
		return nil, e
	}
	return out, nil
}
func decode(r *bufio.Reader) (value, error) {
	line, e := r.ReadString('\n')
	if e != nil {
		return value{}, e
	}
	if len(line) < 3 || !strings.HasSuffix(line, "\r\n") {
		return value{}, errFraming
	}
	v := value{kind: line[0], text: []byte(line[1 : len(line)-2])}
	switch v.kind {
	case '+', '-', '(', ':', ',', '#', '_':
		if !utf8.Valid(v.text) {
			return value{}, errFraming
		}
		if v.kind == ':' {
			n, e := strconv.ParseInt(strings.TrimSpace(string(v.text)), 10, 64)
			if e != nil {
				return value{}, errFraming
			}
			v.text = []byte(strconv.FormatInt(n, 10))
		}
		if v.kind == '#' && string(v.text) != "t" && string(v.text) != "f" {
			return value{}, errFraming
		}
		if v.kind == ',' {
			v.text = []byte(strings.TrimSpace(string(v.text)))
			if _, e = strconv.ParseFloat(string(v.text), 64); e != nil {
				return value{}, errFraming
			}
		}
		return v, nil
	case '$', '!', '=':
		n, e := strconv.ParseInt(string(v.text), 10, 64)
		if e != nil {
			return value{}, errFraming
		}
		if n < 0 {
			if v.kind == '$' {
				return value{kind: '_'}, nil
			}
			return value{}, errFraming
		}
		if n > int64(defaultLimits().bytes) {
			return value{}, errBudget
		}
		raw := make([]byte, int(n)+2)
		if _, e = io.ReadFull(r, raw); e != nil {
			return value{}, e
		}
		if raw[len(raw)-2] != '\r' || raw[len(raw)-1] != '\n' {
			return value{}, errFraming
		}
		v.text = raw[:len(raw)-2]
		if v.kind == '!' {
			v.text = []byte(lossyUTF8(v.text))
		}
		if v.kind == '=' {
			_, text, ok := strings.Cut(lossyUTF8(v.text), ":")
			if !ok {
				return value{}, errFraming
			}
			v.text = []byte(text)
		}
		return v, nil
	case '*', '~', '>', '%', '|':
		n, e := strconv.ParseInt(string(v.text), 10, 64)
		if e != nil {
			return value{}, errFraming
		}
		if v.kind == '>' && n <= 0 {
			return value{kind: '>', items: []value{{kind: '+', text: []byte("")}}}, nil
		}
		if n < 0 && (v.kind == '*' || v.kind == '~') {
			return value{kind: '_'}, nil
		}
		if n < 0 {
			return value{}, errFraming
		}
		if v.kind == '%' || v.kind == '|' {
			if n > int64(defaultLimits().nodes)/2 {
				return value{}, errBudget
			}
			n *= 2
		}
		if n > int64(defaultLimits().nodes) {
			return value{}, errBudget
		}
		v.text = nil
		v.items = make([]value, 0, int(n))
		for i := int64(0); i < n; i++ {
			item, e := decode(r)
			if e != nil {
				return value{}, e
			}
			v.items = append(v.items, item)
		}
		if v.kind == '>' {
			first := &v.items[0]
			if (first.kind != '+' && first.kind != '$') || !utf8.Valid(first.text) {
				return value{}, errFraming
			}
			first.kind = '+'
		}
		if v.kind == '|' {
			data, e := decode(r)
			if e != nil {
				return value{}, e
			}
			v.data = &data
		}
		return v, nil
	}
	return value{}, errFraming
}

func (c *connection) failure() error {
	c.failureMu.Lock()
	defer c.failureMu.Unlock()
	if c.failureErr != nil {
		return c.failureErr
	}
	return errors.New("Redis connection interrupted; retry to reconnect")
}
