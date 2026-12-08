package netguard

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"testing"
)

func TestSourceGETRawProxyCannotSkipTargetDNSGuard(t *testing.T) {
	g := sourcePercentGuard("127.0.0.1")
	proxy, _ := url.Parse("http://8.8.8.8:8080")
	g.Proxy = func(*http.Request) (*url.URL, error) { return proxy, nil }
	dials := 0
	g.DialContext = func(context.Context, string, string) (net.Conn, error) {
		dials++
		return nil, fmt.Errorf("private target reached proxy dial")
	}
	base := g.NewClient()
	defer base.CloseIdleConnections()
	transport, err := NewSourceGETTransport(SourceGETTransportOptions{Guard: g, Base: base.Transport})
	if err != nil {
		t.Fatal(err)
	}
	request, err := NewSourceGETRequest(context.Background(), "http://public.example/a%%b")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = transport.RoundTrip(request); err == nil || dials != 0 {
		t.Fatalf("target DNS guard must reject before proxy dial: dials=%d err=%v", dials, err)
	}
}
