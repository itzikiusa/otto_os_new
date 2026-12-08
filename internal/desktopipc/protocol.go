//go:build darwin || linux

// Package desktopipc authenticates an installed native host over a private
// kernel-identified Unix connection. It does not classify WebKit processes,
// register a collector, grant consent or serialize an opaque native receipt.
package desktopipc

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"sync"
	"time"
)

var (
	ErrUnauthorized = errors.New("desktop IPC peer is not authorized")
	ErrClosed       = errors.New("desktop IPC owner is closed")
	ErrProtocol     = errors.New("invalid desktop IPC control frame")
	ErrInUse        = errors.New("desktop IPC endpoint already has an owner")
)

const handshakeTimeout = 5 * time.Second
const frameSize = 42

func control(magic string, nonce []byte) []byte {
	b := make([]byte, 10+len(nonce))
	copy(b, magic)
	binary.BigEndian.PutUint16(b[8:10], 1)
	copy(b[10:], nonce)
	return b
}
func validControl(b []byte, magic string) bool {
	return len(b) >= 10 && string(b[:8]) == magic && binary.BigEndian.Uint16(b[8:10]) == 1
}
func serverHandshake(c *net.UnixConn) error {
	if err := serverChallenge(c); err != nil {
		return err
	}
	return writeFull(c, control("OTTO-ACK", nil))
}
func serverChallenge(c *net.UnixConn) error {
	nonce := make([]byte, 32)
	if _, err := rand.Read(nonce); err != nil {
		return err
	}
	if err := writeFull(c, control("OTTO-IPC", nonce)); err != nil {
		return err
	}
	response := make([]byte, frameSize)
	if _, err := io.ReadFull(c, response); err != nil {
		return errors.Join(ErrProtocol, err)
	}
	if !validControl(response, "OTTO-HST") || !bytes.Equal(response[10:], nonce) {
		return ErrProtocol
	}
	return nil
}
func clientHandshake(c *net.UnixConn) error { return clientHandshakeKind(c, "OTTO-ACK") }
func clientHandshakeKind(c *net.UnixConn, acknowledgment string) error {
	challenge := make([]byte, frameSize)
	if _, err := io.ReadFull(c, challenge); err != nil {
		return errors.Join(ErrProtocol, err)
	}
	if !validControl(challenge, "OTTO-IPC") {
		return ErrProtocol
	}
	if err := writeFull(c, control("OTTO-HST", challenge[10:])); err != nil {
		return err
	}
	ack := make([]byte, 10)
	if _, err := io.ReadFull(c, ack); err != nil {
		return errors.Join(ErrProtocol, err)
	}
	if !validControl(ack, acknowledgment) {
		return ErrProtocol
	}
	return nil
}
func writeFull(w io.Writer, b []byte) error {
	for len(b) > 0 {
		n, err := w.Write(b)
		if n > 0 {
			b = b[n:]
		}
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrNoProgress
		}
	}
	return nil
}
func setHandshakeDeadline(ctx context.Context, c *net.UnixConn) error {
	deadline := time.Now().Add(handshakeTimeout)
	if v, ok := ctx.Deadline(); ok && v.Before(deadline) {
		deadline = v
	}
	return c.SetDeadline(deadline)
}

// stop joins a cancellation callback that may already be closing the handle.
func closeOnCancel(ctx context.Context, c *net.UnixConn) func() {
	done := make(chan struct{})
	stop := context.AfterFunc(ctx, func() { defer close(done); _ = c.Close() })
	var once sync.Once
	return func() {
		once.Do(func() {
			if !stop() {
				<-done
			}
		})
	}
}
