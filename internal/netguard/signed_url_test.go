package netguard

import (
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSignedURLPreservesWireBytesHostAndEncodedArtifact(t *testing.T) {
	var encoded bytes.Buffer
	gz := gzip.NewWriter(&encoded)
	gz.Write([]byte("opaque encoded artifact"))
	gz.Close()
	uri := "/bucket/a%2Fb//../literal%252F?X-Amz-Signature=Aa%2fb%2F&empty=&q=+%20"
	var authority string
	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.RequestURI != uri {
			t.Errorf("signed request target changed %q", r.RequestURI)
		}
		if r.Host != authority {
			t.Errorf("signed Host changed %q want %q", r.Host, authority)
		}
		if values := r.Header.Values("Accept-Encoding"); len(values) != 1 || values[0] != "" {
			t.Errorf("signed empty encoding header changed %q", values)
		}
		w.Header().Set("Content-Encoding", "gzip")
		w.Write(encoded.Bytes())
	}))
	defer fixture.Close()
	authority = "PUBLIC.EXAMPLE:" + strings.Split(fixture.Listener.Addr().String(), ":")[1]
	guard := guardWith("8.8.8.8")
	guard.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		if address != "8.8.8.8:"+strings.Split(authority, ":")[1] {
			t.Errorf("unvetted dial %s", address)
		}
		return (&net.Dialer{}).DialContext(ctx, network, fixture.Listener.Addr().String())
	}
	client := guard.NewClientWithOptions(ClientOptions{PreserveSignedURLBytes: true, DisableCompression: true})
	defer client.CloseIdleConnections()
	request, err := http.NewRequest("GET", "http://"+authority+uri, nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Accept-Encoding", "")
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(raw, encoded.Bytes()) || response.Uncompressed || response.Header.Get("Content-Encoding") != "gzip" {
		t.Fatal("encoded artifact was transparently decoded")
	}
	if request.URL.RequestURI() != uri || request.Host != authority {
		t.Fatal("caller signed request mutated")
	}
	if _, err = client.Get("http://127.0.0.1/private"); err == nil {
		t.Fatal("signed option bypassed literalguard")
	}
}

func TestSignedURLForceQueryAndCallerRedirectRefusal(t *testing.T) {
	var requests int
	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.RequestURI != "/bucket/key?" {
			t.Errorf("signed empty query lost %q", r.RequestURI)
		}
		w.Header().Set("Location", "http://other.public.example/changed")
		w.WriteHeader(http.StatusFound)
	}))
	defer fixture.Close()
	guard := guardWith("8.8.8.8")
	guard.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		if address != "8.8.8.8:80" {
			t.Errorf("unvetted dial %s", address)
		}
		return (&net.Dialer{}).DialContext(ctx, network, fixture.Listener.Addr().String())
	}
	client := guard.NewClientWithOptions(ClientOptions{PreserveSignedURLBytes: true, DisableCompression: true})
	defer client.CloseIdleConnections()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	response, err := client.Get("http://public.example/bucket/key?")
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, response.Body)
	response.Body.Close()
	if response.StatusCode != 302 || requests != 1 {
		t.Fatal("signed transfer followed redirect", response.StatusCode, requests)
	}
}
