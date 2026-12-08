package kafka

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"net"
	"testing"
	"time"
)

func sourceRuntimePipes(t *testing.T) (*brokerProxyState, net.Conn, net.Conn) {
	t.Helper()
	state, e := newBrokerProxyState(context.Background(), unexpectedDial, nil)
	if e != nil {
		t.Fatal(e)
	}
	app, client := net.Pipe()
	broker, server := net.Pipe()
	done := make(chan error, 1)
	go func() { done <- state.pump(client, broker) }()
	app.SetDeadline(time.Now().Add(3 * time.Second))
	server.SetDeadline(time.Now().Add(3 * time.Second))
	t.Cleanup(func() {
		app.Close()
		server.Close()
		select {
		case e := <-done:
			if e != nil {
				t.Error(e)
			}
		case <-time.After(time.Second):
			t.Error("pump did not join")
		}
		state.close()
	})
	return state, app, server
}
func sourceExchange(t *testing.T, from, to net.Conn, body []byte) []byte {
	t.Helper()
	sent := make(chan error, 1)
	go func() { sent <- proxyWriteFrame(from, body) }()
	out, e := proxyReadFrame(to)
	if e != nil {
		t.Fatal(e)
	}
	if e = <-sent; e != nil {
		t.Fatal(e)
	}
	return out
}
func sourceSingleMetadata(correlation int32, host string) []byte {
	out := i32(i32(i32(i32(nil, correlation), 0), 1), 101)
	out = str(out, host)
	out = i32(out, 9094)
	out = i16(out, -1)
	return out
}
func TestSourceProxyOriginalMetadataPumpAssertions(t *testing.T) {
	_, app, server := sourceRuntimePipes(t)
	req := i32(i16(i16(nil, 3), 4), 55)
	req = i16(req, 1)
	req = append(req, 'x')
	got := sourceExchange(t, app, server, req)
	if !bytes.Equal(got[:2], []byte{0, 3}) {
		t.Fatal(got)
	}
	out := sourceExchange(t, server, app, sourceSingleMetadata(55, "b-1.msk.amazonaws.com"))
	eps, e := MetadataBrokerEndpoints(out, 4)
	if e != nil {
		t.Fatal(e)
	}
	if len(eps) != 1 {
		t.Fatal(eps)
	}
	if eps[0].Host != "127.0.0.1" {
		t.Fatal(eps)
	}
	if eps[0].Port == 9094 {
		t.Fatal(eps)
	}
}
func TestSourceProxyOriginalStreamThenTrackedResponseAssertions(t *testing.T) {
	_, app, server := sourceRuntimePipes(t)
	frame := i32(nil, 7)
	for i := 0; i < 1024*1024; i++ {
		frame = append(frame, byte(i%251))
	}
	firstWire := binary.BigEndian.AppendUint32(nil, uint32(len(frame)))
	firstWire = append(firstWire, frame[:1004]...)
	sent := make(chan error, 1)
	go func() { _, e := server.Write(firstWire); sent <- e }()
	app.SetReadDeadline(time.Now().Add(2 * time.Second))
	first := make([]byte, 4+1004)
	if _, e := io.ReadFull(app, first); e != nil {
		t.Fatal("head did not arrive before rest sent", e)
	}
	if e := <-sent; e != nil {
		t.Fatal(e)
	}
	app.SetReadDeadline(time.Now().Add(3 * time.Second))
	if !bytes.Equal(first[4:8], []byte{0, 0, 0, 7}) {
		t.Fatal(first[:8])
	}
	go func() { _, e := server.Write(frame[1004:]); sent <- e }()
	tail := make([]byte, len(frame)-1004)
	if _, e := io.ReadFull(app, tail); e != nil {
		t.Fatal(e)
	}
	if e := <-sent; e != nil {
		t.Fatal(e)
	}
	if !bytes.Equal(tail, frame[1004:]) {
		t.Fatal("forwarded bytes changed")
	}
	req := i32(i16(i16(nil, 3), 4), 56)
	req = i16(req, -1)
	got := sourceExchange(t, app, server, req)
	if !bytes.Equal(got, req) {
		t.Fatal(got, req)
	}
	out := sourceExchange(t, server, app, sourceSingleMetadata(56, "b-2.msk.amazonaws.com"))
	eps, e := MetadataBrokerEndpoints(out, 4)
	if e != nil {
		t.Fatal(e)
	}
	if eps[0].Host != "127.0.0.1" {
		t.Fatal(eps)
	}
}

func TestSourceProxyOriginalDialPermitReleasedWhileConnectionStaysUp(t *testing.T) {
	upstream, peer := net.Pipe()
	defer peer.Close()
	defer upstream.Close()
	go func() {
		frame, err := proxyReadFrame(peer)
		if err == nil {
			_ = proxyWriteFrame(peer, frame)
		}
	}()
	state, err := newBrokerProxyState(context.Background(), func(context.Context, Endpoint) (net.Conn, error) {
		return upstream, nil
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer state.close()
	app, client := net.Pipe()
	defer app.Close()
	state.dialSlots <- struct{}{}
	state.sockets[client] = struct{}{}
	state.wg.Add(1)
	if cap(state.dialSlots)-len(state.dialSlots) != 63 {
		t.Fatal("expected MAX_INFLIGHT_CONNS - 1 permits")
	}
	done := make(chan struct{})
	go func() { defer close(done); state.handle(client, Endpoint{Host: "broker.internal", Port: 9094}) }()
	deadline := time.Now().Add(5 * time.Second)
	for len(state.dialSlots) != 0 {
		if !time.Now().Before(deadline) {
			t.Fatal("permit still held by an established connection")
		}
		time.Sleep(20 * time.Millisecond)
	}
	select {
	case <-done:
		t.Fatal("the connection itself must stay up")
	default:
	}
	// An ordinary frame proves the observed idle handler is a live tunnel.
	app.SetDeadline(time.Now().Add(time.Second))
	frame := i32(i16(i16(nil, 0), 7), 55)
	if err := proxyWriteFrame(app, frame); err != nil {
		t.Fatal(err)
	}
	if got, err := proxyReadFrame(app); err != nil || !bytes.Equal(got, frame) {
		t.Fatal(got, err)
	}
	app.Close()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("owned handler did not join")
	}
}
