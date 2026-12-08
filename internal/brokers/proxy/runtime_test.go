package proxy

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"net"
	"reflect"
	"testing"
	"time"
)

func proxyWriteFrame(w io.Writer, b []byte) error {
	prefix := binary.BigEndian.AppendUint32(nil, uint32(len(b)))
	if _, e := w.Write(prefix); e != nil {
		return e
	}
	_, e := w.Write(b)
	return e
}
func proxyReadFrame(r io.Reader) ([]byte, error) {
	var prefix [4]byte
	if _, e := io.ReadFull(r, prefix[:]); e != nil {
		return nil, e
	}
	b := make([]byte, binary.BigEndian.Uint32(prefix[:]))
	_, e := io.ReadFull(r, b)
	return b, e
}
func TestSourceProxyBootstrapParsing(t *testing.T) {
	for _, tc := range []struct {
		input string
		want  []Endpoint
	}{{"b-1.msk.amazonaws.com:9094, b-2.msk.amazonaws.com:9094", []Endpoint{{"b-1.msk.amazonaws.com", 9094}, {"b-2.msk.amazonaws.com", 9094}}}, {"host-only,,h2:9095", []Endpoint{{"host-only", 9092}, {"h2", 9095}}}, {" h:garbage,:9094,h:+23 ", []Endpoint{{"h", 9092}, {":9094", 9092}, {"h", 23}}}} {
		if got := ParseBootstrap(tc.input); !reflect.DeepEqual(got, tc.want) {
			t.Fatal(got, tc.want)
		}
	}
}
func TestSourceProxyFrameLengthsAndPartialPrefix(t *testing.T) {
	for _, value := range []int32{-1, 256*1024*1024 + 1} {
		_, _, e := readKafkaFrameLen(bytes.NewReader(binary.BigEndian.AppendUint32(nil, uint32(value))))
		if e == nil || e.Error() != "kafka frame length out of range" {
			t.Fatal(e)
		}
	}
	if _, ok, e := readKafkaFrameLen(bytes.NewReader([]byte{0, 0})); e != nil || ok {
		t.Fatal(ok, e)
	}
	if n, ok, e := readKafkaFrameLen(bytes.NewReader([]byte{0, 0, 0, 0})); e != nil || !ok || n != 0 {
		t.Fatal(n, ok, e)
	}
}

func TestSourceProxyPumpRewritesMetadataEndToEnd(t *testing.T) {
	state, e := newBrokerProxyState(context.Background(), "127.0.0.1:1", false, nil)
	if e != nil {
		t.Fatal(e)
	}
	defer state.close()
	app, client := net.Pipe()
	broker, server := net.Pipe()
	defer app.Close()
	defer server.Close()
	app.SetDeadline(time.Now().Add(2 * time.Second))
	server.SetDeadline(time.Now().Add(2 * time.Second))
	done := make(chan error, 1)
	go func() { done <- state.pump(client, broker) }()
	req := i32(i16(i16(nil, APIMetadata), 4), 7)
	writeDone := make(chan error, 1)
	go func() { writeDone <- proxyWriteFrame(app, req) }()
	got, e := proxyReadFrame(server)
	if e != nil || !bytes.Equal(got, req) {
		t.Fatal(got, e)
	}
	if e = <-writeDone; e != nil {
		t.Fatal(e)
	}
	go func() { writeDone <- proxyWriteFrame(server, metadata()) }()
	rewritten, e := proxyReadFrame(app)
	if e != nil {
		t.Fatal(e)
	}
	if e = <-writeDone; e != nil {
		t.Fatal(e)
	}
	endpoints, e := MetadataBrokerEndpoints(rewritten, 4)
	if e != nil || len(endpoints) != 2 {
		t.Fatal(endpoints, e)
	}
	for _, endpoint := range endpoints {
		if endpoint.Host != "127.0.0.1" || endpoint.Port == 0 {
			t.Fatal(endpoint)
		}
		original, ok := state.realEndpoint(endpoint.Port)
		if !ok || original.Port != 9094 {
			t.Fatal(original, ok)
		}
	}
	if !bytes.HasSuffix(rewritten, []byte("TRAILING-TOPICS-BYTES")) {
		t.Fatal("opaque metadata tail changed")
	}
	app.Close()
	select {
	case e := <-done:
		if e != nil {
			t.Fatal(e)
		}
	case <-time.After(time.Second):
		t.Fatal("pump did not join both directions")
	}
}

func TestSourceProxyStreamsUntrackedFramesBeforeWholeBody(t *testing.T) {
	state, e := newBrokerProxyState(context.Background(), "127.0.0.1:1", false, nil)
	if e != nil {
		t.Fatal(e)
	}
	defer state.close()
	app, client := net.Pipe()
	broker, server := net.Pipe()
	defer app.Close()
	defer server.Close()
	app.SetDeadline(time.Now().Add(2 * time.Second))
	server.SetDeadline(time.Now().Add(2 * time.Second))
	done := make(chan error, 1)
	go func() { done <- state.pump(client, broker) }()
	for _, direction := range []bool{true, false} {
		source, target := net.Conn(app), net.Conn(server)
		head := i32(i16(i16(nil, 0), 7), 9)
		if !direction {
			source, target = server, app
			head = i32(nil, 9)
		}
		const size = 1024 * 1024
		first := append(binary.BigEndian.AppendUint32(nil, size), head...)
		first = append(first, []byte("prefix-bytes")...)
		writeDone := make(chan error, 1)
		go func() { _, e := source.Write(first); writeDone <- e }()
		seen := make([]byte, len(first))
		if _, e = io.ReadFull(target, seen); e != nil || !bytes.Equal(first, seen) {
			t.Fatal("stream waited for whole frame", e)
		}
		if e = <-writeDone; e != nil {
			t.Fatal(e)
		}
		tail := make([]byte, size-len(first)+4)
		go func() { _, e := source.Write(tail); writeDone <- e }()
		if n, e := io.CopyN(io.Discard, target, int64(len(tail))); e != nil || n != int64(len(tail)) {
			t.Fatal(n, e)
		}
		if e = <-writeDone; e != nil {
			t.Fatal(e)
		}
	}
	app.Close()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("stream pump leak")
	}
}

func TestSourceProxyMalformedRewriteKeepsOriginal(t *testing.T) {
	state, e := newBrokerProxyState(context.Background(), "127.0.0.1:1", false, nil)
	if e != nil {
		t.Fatal(e)
	}
	defer state.close()
	original := []byte{0, 0, 0, 7, 0}
	if got := state.transformResponse(original, APIMetadata, 4); !bytes.Equal(got, original) {
		t.Fatal("parse failure modified metadata")
	}
}
