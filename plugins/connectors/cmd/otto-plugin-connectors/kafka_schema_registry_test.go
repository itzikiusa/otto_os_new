package main

import (
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
)

func TestRegistryVersionsPinsTheDialAndDoesNotFollowRedirects(t *testing.T) {
	const path = "/fixture/subjects/orders%2Fcreated%3A%C2%A3/versions"
	const hostname = "registry.invalid"
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		host, _, err := net.SplitHostPort(r.Host)
		username, password, authorized := r.BasicAuth()
		if err != nil || host != hostname || !authorized || username != "fixture" || password != "temporary" {
			t.Error("Registry host or authorization changed")
		}
		switch r.URL.EscapedPath() {
		case path:
			fmt.Fprint(w, "[2,1,2]")
		case "/fixture/subjects/redirect/versions":
			w.Header().Set("Location", path)
			w.WriteHeader(http.StatusFound)
		default:
			t.Errorf("unexpected Registry request %q", r.URL.EscapedPath())
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	endpoint, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	origin := endpoint.Scheme + "://" + net.JoinHostPort(hostname, endpoint.Port())
	username, password := "fixture", "temporary"
	req := registryVersionsRequest{
		URL: origin + path, Addresses: []string{server.Listener.Addr().String()},
		Username: &username, Password: &password,
	}
	out, err := registryVersions(t.Context(), req)
	if err != nil || out.Status != http.StatusOK || string(out.Body) != "[2,1,2]" {
		t.Fatal(out, err)
	}
	req.URL = origin + "/fixture/subjects/redirect/versions"
	out, err = registryVersions(t.Context(), req)
	if err != nil || out.Status != http.StatusFound || calls.Load() != 2 {
		t.Fatal(out, err, calls.Load())
	}
}
