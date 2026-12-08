package apiclient

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestSourceOneShotUserAgentWireFields(t *testing.T) {
	for _, h2 := range []bool{false, true} {
		for _, redirect := range []bool{false, true} {
			for _, tc := range []struct {
				name    string
				headers any
				want    string
			}{
				{"absent", nil, "Otto-ApiClient/1.0"},
				{"explicit-empty", []any{map[string]any{"key": "user-agent", "value": ""}}, ""},
				{"custom", []any{map[string]any{"key": "User-Agent", "value": "Private-Review-UA/1"}}, "Private-Review-UA/1"},
				{"disabled", []any{map[string]any{"key": "User-Agent", "value": "ignored", "enabled": false}}, "Otto-ApiClient/1.0"},
			} {
				t.Run(fmt.Sprintf("redirect=%t/%s", redirect, tc.name), func(t *testing.T) {
					r := testRepo(t)
					allowLocal(t, r, "w1")
					type observation struct {
						value   string
						present bool
						proto   int
					}
					seen := make(chan observation, 2)
					peer := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
						_, present := q.Header["User-Agent"]
						seen <- observation{q.Header.Get("User-Agent"), present, q.ProtoMajor}
						if q.URL.Path == "/start" {
							http.Redirect(w, q, "/final", 302)
							return
						}
						fmt.Fprint(w, "ua="+q.Header.Get("User-Agent"))
					}))
					if h2 {
						peer.EnableHTTP2 = true
						peer.StartTLS()
					} else {
						peer.Start()
					}
					defer peer.Close()
					e := newTestExecutor(t, r, &memorySecrets{values: map[string]string{}})
					path := "/final"
					count := 1
					if redirect {
						path = "/start"
						count = 2
					}
					verify := false
					out, err := e.Execute(context.Background(), "w1", "alice", ExecuteRequest{Method: "GET", URL: peer.URL + path, Headers: tc.headers, VerifySSL: &verify})
					if err != nil || out.Status != 200 {
						t.Fatal(out, err)
					}
					for i := 0; i < count; i++ {
						got := <-seen
						proto := 1
						if h2 {
							proto = 2
						}
						if got.value != tc.want || !got.present || got.proto != proto {
							t.Errorf("wire hop%d %+v want literal field %q protocol%d", i, got, tc.want, proto)
						}
					}
					if out.Body != "ua="+tc.want {
						t.Error(out.Body)
					}
				})
			}
		}
	}
}
