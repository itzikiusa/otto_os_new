package main

import (
	"context"
	"errors"
	"io"
	"net"
	"time"
)

// connectExportSocket establishes the existing nonce-confirmed private handoff.
// Keep the initial timeout for setup only; row/byte I/O follows request context
// and the consumer's backpressure for the lifetime of an export.
func connectExportSocket(ctx context.Context, path, nonce string) (net.Conn, func(), error) {
	dialer := net.Dialer{Timeout: 5 * time.Second}
	socket, err := dialer.DialContext(ctx, "unix", path)
	if err != nil {
		return nil, nil, err
	}
	stop := context.AfterFunc(ctx, func() { _ = socket.Close() })
	closeSocket := func() { stop(); _ = socket.Close() }
	accept := func() error {
		if err := socket.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
			return err
		}
		if _, err := io.WriteString(socket, nonce); err != nil {
			return err
		}
		var reply [1]byte
		if _, err := io.ReadFull(socket, reply[:]); err != nil {
			return err
		}
		if reply[0] != 1 {
			return errors.New("private export channel was not accepted")
		}
		return socket.SetDeadline(time.Time{})
	}
	if err := accept(); err != nil {
		closeSocket()
		return nil, nil, err
	}
	return socket, closeSocket, nil
}
