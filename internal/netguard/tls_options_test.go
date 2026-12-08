package netguard

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
)

func TestClientTLSVerificationRequiresExplicitOptOut(t *testing.T) {
	observed := make(chan [2]string, 1)
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		observed <- [2]string{r.Host, r.TLS.ServerName}
		io.WriteString(w, "private TLS fixture")
	}))
	server.Config.ErrorLog = log.New(io.Discard, "", 0)
	server.StartTLS()
	defer server.Close()
	for _, tc := range []struct {
		name    string
		options *ClientOptions
		allow   bool
	}{
		{name: "existing-default"}, {name: "zero-options", options: &ClientOptions{}},
		{name: "explicit-opt-out", options: &ClientOptions{SkipTLSVerification: true}, allow: true},
		{name: "default-after-opt-out"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var dials atomic.Int32
			g := guardWith("8.8.8.8")
			g.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
				dials.Add(1)
				if address != "8.8.8.8:443" {
					t.Errorf("dial bypassed vetted DNS address: %s", address)
				}
				return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
			}
			client := g.NewClient()
			if tc.options != nil {
				client = g.NewClientWithOptions(*tc.options)
			}
			defer client.CloseIdleConnections()
			response, err := client.Get("https://public.example/")
			if !tc.allow {
				var certError *tls.CertificateVerificationError
				if !errors.As(err, &certError) {
					t.Fatalf("default did not reject fixture certificate: %v", err)
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				defer response.Body.Close()
				body, err := io.ReadAll(response.Body)
				if err != nil || string(body) != "private TLS fixture" {
					t.Fatalf("TLS body=%q err=%v", body, err)
				}
				seen := <-observed
				if seen != [2]string{"public.example", "public.example"} {
					t.Fatalf("authority/SNI changed: %q/%q", seen[0], seen[1])
				}
			}
			if dials.Load() != 1 {
				t.Fatalf("dial count %d", dials.Load())
			}
		})
	}
}

func TestClientTLSOptOutRetainsLiteralDNSAndRedirectGuard(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		target := "https://127.0.0.1/private"
		if r.URL.Path == "/dns" {
			target = "https://private.example/private"
		}
		http.Redirect(w, r, target, http.StatusFound)
	}))
	defer server.Close()
	var dials atomic.Int32
	g := &Guard{Proxy: directProxy, Resolver: resolverFunc(func(_ context.Context, _, host string) ([]netip.Addr, error) {
		ip := "8.8.8.8"
		if host == "private.example" {
			ip = "127.0.0.1"
		}
		return []netip.Addr{netip.MustParseAddr(ip)}, nil
	}), DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
		dials.Add(1)
		if address != "8.8.8.8:443" {
			t.Errorf("unexpected guarded dial %s", address)
		}
		return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
	}}
	client := g.NewClientWithOptions(ClientOptions{SkipTLSVerification: true})
	defer client.CloseIdleConnections()
	if _, err := client.Get("https://127.0.0.1/"); err == nil || dials.Load() != 0 {
		t.Fatalf("literal escaped guard: %v dials=%d", err, dials.Load())
	}
	response, err := client.Get("https://public.example/literal")
	if err != nil {
		t.Fatal(err)
	}
	// Consume the allowed public response so the following request can reuse
	// its connection; closing an unread redirect body may retire it.
	io.Copy(io.Discard, response.Body)
	response.Body.Close()
	if response.StatusCode != http.StatusFound {
		t.Fatalf("blocked redirect was followed: %d", response.StatusCode)
	}
	if _, err = client.Get("https://private.example/"); err == nil {
		t.Fatal("private DNS escaped guard")
	}
	if _, err = client.Get("https://public.example/dns"); err == nil {
		t.Fatal("private redirect DNS escaped guard")
	}
	if dials.Load() != 1 {
		t.Fatalf("blocked target was dialed: %d", dials.Load())
	}
}

func TestClientTLSOptOutRetainsConfiguredHTTPProxy(t *testing.T) {
	target := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "proxied TLS") }))
	defer target.Close()
	var connects atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "CONNECT" || r.Host != "public.example:443" {
			t.Errorf("unexpected proxy request %s %s", r.Method, r.Host)
			http.Error(w, "bad CONNECT", 400)
			return
		}
		upstream, err := net.Dial("tcp", target.Listener.Addr().String())
		if err != nil {
			t.Error(err)
			http.Error(w, "fixture", 500)
			return
		}
		downstream, buffer, err := w.(http.Hijacker).Hijack()
		if err != nil {
			upstream.Close()
			t.Error(err)
			return
		}
		defer downstream.Close()
		defer upstream.Close()
		connects.Add(1)
		buffer.WriteString("HTTP/1.1 200 Connection Established\r\n\r\n")
		buffer.Flush()
		go io.Copy(upstream, buffer)
		io.Copy(downstream, upstream)
	}))
	defer proxy.Close()
	proxyURL, _ := url.Parse(proxy.URL)
	g := &Guard{Proxy: http.ProxyURL(proxyURL), Resolver: resolverFunc(func(context.Context, string, string) ([]netip.Addr, error) {
		t.Error("numeric proxy unexpectedly resolved")
		return nil, nil
	})}
	client := g.NewClientWithOptions(ClientOptions{SkipTLSVerification: true})
	defer client.CloseIdleConnections()
	response, err := client.Get("https://public.example/")
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil || strings.TrimSpace(string(body)) != "proxied TLS" || connects.Load() != 1 {
		t.Fatalf("proxy result=%q err=%v connects=%d", body, err, connects.Load())
	}
}
