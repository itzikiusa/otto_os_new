package sourcehttp_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"otto/internal/sourcehttp"
	"testing"
	"time"
)

func TestSourceEmptyUserAgentDefaultUnchanged(t *testing.T) {
	for _, h2 := range []bool{false, true} {
		for _, alias := range []bool{false, true} {
			name := "http1"
			wantProto := 1
			if h2 {
				name = "http2"
				wantProto = 2
			}
			if alias {
				name += "/valid-header-map-alias"
			} else {
				name += "/canonical-empty"
			}
			t.Run(name, func(t *testing.T) {
				type observed struct {
					present  bool
					value    string
					protocol int
				}
				seen := make(chan observed, 1)
				handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					_, present := r.Header["User-Agent"]
					seen <- observed{present, r.Header.Get("User-Agent"), r.ProtoMajor}
					io.WriteString(w, "owned-wire-peer")
				})
				peer := httptest.NewUnstartedServer(handler)
				if h2 {
					peer.EnableHTTP2 = true
					peer.StartTLS()
				} else {
					peer.Start()
				}
				defer peer.Close()
				base := peer.Client().Transport.(*http.Transport).Clone()
				base.Proxy = nil
				pool, e := sourcehttp.New(sourcehttp.ConnectionFactory(base), sourcehttp.Options{IdleTimeout: time.Second})
				if e != nil {
					t.Fatal(e)
				}
				defer pool.CloseIdleConnections()
				client := &http.Client{Transport: pool, Timeout: 2 * time.Second}
				request, e := http.NewRequest("GET", peer.URL, nil)
				if e != nil {
					t.Fatal(e)
				}
				request.Header["User-Agent"] = []string{""}
				if alias {
					request.Header["User-Agent"] = nil
					request.Header["user-agent"] = []string{""}
				}
				response, e := client.Do(request)
				if e != nil {
					t.Fatal(e)
				}
				_, e = io.ReadAll(response.Body)
				response.Body.Close()
				if e != nil {
					t.Fatal(e)
				}
				got := <-seen
				if got.protocol != wantProto || response.ProtoMajor != wantProto {
					t.Fatalf("protocol changed: request%d response%d want%d", got.protocol, response.ProtoMajor, wantProto)
				}
				if got.present != (alias && !h2) || got.value != "" {
					t.Fatalf("source explicit-empty field missing/changed: present=%t value=%q protocol=%d", got.present, got.value, got.protocol)
				}
			})
		}
	}
}
