//go:build darwin || linux

package codexapp

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
)

func rpcIDKey(id json.RawMessage) (string, error) {
	id = bytes.TrimSpace(id)
	if len(id) == 0 || len(id) > 1024 || !json.Valid(id) {
		return "", fmt.Errorf("%w: invalid RPC id", ErrProtocol)
	}
	if id[0] == '"' {
		var value string
		if err := json.Unmarshal(id, &value); err != nil {
			return "", fmt.Errorf("%w: invalid string RPC id", ErrProtocol)
		}
		return "s:" + value, nil
	}
	value, err := strconv.ParseInt(string(id), 10, 64)
	if err != nil {
		return "", fmt.Errorf("%w: RPC id must be integer or string", ErrProtocol)
	}
	return "n:" + strconv.FormatInt(value, 10), nil
}

func (c *Client) drainStderr() {
	defer c.workers.Done()
	// Drain without retaining secrets or allowing diagnostics to block the peer.
	_, _ = io.Copy(io.Discard, c.process.stderr)
}

func (c *Client) readStdout() {
	defer c.workers.Done()
	defer close(c.stdoutDone)
	size := 32 * 1024
	if c.o.MaxFrameBytes+1 < size {
		size = c.o.MaxFrameBytes + 1
	}
	r := bufio.NewReaderSize(c.process.stdout, size)
	var frame []byte
	for {
		part, err := r.ReadSlice('\n')
		if len(frame)+len(part) > c.o.MaxFrameBytes {
			c.stop(ErrFrameTooLarge)
			return
		}
		frame = append(frame, part...)
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if err != nil {
			if c.ctx.Err() != nil {
				return
			}
			if errors.Is(err, io.EOF) {
				if len(frame) > 0 {
					c.stop(fmt.Errorf("%w: truncated stdout frame", ErrProtocol))
				} else {
					c.stop(ErrClosed)
				}
			} else {
				c.stop(fmt.Errorf("read app-server stdout: %w", err))
			}
			return
		}
		if err := c.acceptFrame(frame); err != nil {
			c.stop(err)
			return
		}
		frame = frame[:0]
	}
}

func (c *Client) acceptFrame(frame []byte) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(frame, &fields); err != nil || fields == nil {
		return fmt.Errorf("%w: stdout is not a JSON object", ErrProtocol)
	}
	methodRaw, hasMethod := fields["method"]
	id, hasID := fields["id"]
	result, hasResult := fields["result"]
	errorRaw, hasError := fields["error"]
	if hasMethod {
		var method string
		if json.Unmarshal(methodRaw, &method) != nil || method == "" || hasResult || hasError {
			return fmt.Errorf("%w: invalid request envelope", ErrProtocol)
		}
		params := append(json.RawMessage(nil), fields["params"]...)
		if hasID {
			key, err := rpcIDKey(id)
			if err != nil {
				return err
			}
			c.mu.Lock()
			if c.cause != nil {
				err := c.cause
				c.mu.Unlock()
				return err
			}
			if _, exists := c.serverRequests[key]; exists {
				c.mu.Unlock()
				return fmt.Errorf("%w: duplicate live server request id", ErrProtocol)
			}
			if len(c.serverRequests) >= c.o.MaxPending {
				c.mu.Unlock()
				return ErrBackpressure
			}
			c.serverRequests[key] = &serverRequest{}
			c.mu.Unlock()
		} else if method == "serverRequest/resolved" {
			var resolved struct {
				RequestID json.RawMessage `json:"requestId"`
			}
			if json.Unmarshal(params, &resolved) != nil {
				return fmt.Errorf("%w: invalid request resolution", ErrProtocol)
			}
			key, err := rpcIDKey(resolved.RequestID)
			if err != nil {
				return err
			}
			c.mu.Lock()
			delete(c.serverRequests, key)
			c.mu.Unlock()
		}
		message := Message{ID: append(json.RawMessage(nil), id...), Method: method, Params: params}
		select {
		case <-c.ctx.Done():
			return c.operationError()
		case c.incoming <- message:
			return nil
		default:
			return ErrBackpressure
		}
	}
	if !hasID || hasResult == hasError {
		return fmt.Errorf("%w: invalid response envelope", ErrProtocol)
	}
	key, err := rpcIDKey(id)
	if err != nil {
		return err
	}
	if len(key) < 3 || key[:2] != "n:" {
		return fmt.Errorf("%w: unexpected response id type", ErrProtocol)
	}
	number, err := strconv.ParseInt(key[2:], 10, 64)
	if err != nil {
		return fmt.Errorf("%w: invalid response id", ErrProtocol)
	}
	var nativeError *RPCError
	if hasError {
		if bytes.Equal(bytes.TrimSpace(errorRaw), []byte("null")) {
			return fmt.Errorf("%w: null RPC error", ErrProtocol)
		}
		nativeError = &RPCError{}
		var required map[string]json.RawMessage
		if json.Unmarshal(errorRaw, &required) != nil || required == nil || required["code"] == nil || required["message"] == nil || bytes.Equal(bytes.TrimSpace(required["code"]), []byte("null")) || bytes.Equal(bytes.TrimSpace(required["message"]), []byte("null")) || json.Unmarshal(errorRaw, nativeError) != nil {
			return fmt.Errorf("%w: invalid RPC error", ErrProtocol)
		}
	}
	c.mu.Lock()
	if number <= 0 || number > c.nextID {
		c.mu.Unlock()
		return fmt.Errorf("%w: response to an unissued request", ErrProtocol)
	}
	ch := c.pending[key[2:]]
	delete(c.pending, key[2:])
	c.mu.Unlock()
	// Never reuse numeric request ids. This makes late cancelled replies safe
	// without an ever-growing tombstone collection.
	if ch == nil {
		return nil
	}
	if nativeError != nil {
		ch <- reply{err: nativeError}
	} else {
		ch <- reply{result: append(json.RawMessage(nil), result...)}
	}
	return nil
}
