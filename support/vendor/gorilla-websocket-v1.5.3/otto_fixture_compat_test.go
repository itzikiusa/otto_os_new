// Copyright 2026 Otto contributors. Licensed under the upstream BSD-style LICENSE.
package websocket

import (
	"io"
	"net"
	"net/http"
	"testing"
	"time"
)

// The original test returned a plain HTTP200 without taking ownership of the
// CONNECT stream. Serve an actual private tunnel so the peer is valid under
// current net/http framing, retaining the original proxy/auth assertions.
func ottoServeFixtureConnect(t *testing.T, w http.ResponseWriter, r *http.Request) {
	t.Helper()
	host, _, err := net.SplitHostPort(r.Host)
	if err != nil || !net.ParseIP(host).IsLoopback() {
		t.Error("fixture CONNECT target must be owned loopback", r.Host)
		http.Error(w, "fixture target", 400)
		return
	}
	upstream, err := net.DialTimeout("tcp", r.Host, 5*time.Second)
	if err != nil {
		t.Error(err)
		http.Error(w, "fixture upstream", 502)
		return
	}
	defer upstream.Close()
	client, rw, err := w.(http.Hijacker).Hijack()
	if err != nil {
		t.Error(err)
		return
	}
	defer client.Close()
	if _, err = rw.WriteString("HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		t.Error(err)
		return
	}
	if err = rw.Flush(); err != nil {
		t.Error(err)
		return
	}
	done := make(chan struct{}, 2)
	go func() { _, _ = io.Copy(upstream, rw.Reader); done <- struct{}{} }()
	go func() { _, _ = io.Copy(client, upstream); done <- struct{}{} }()
	<-done
	_ = client.Close()
	_ = upstream.Close()
	<-done
}
