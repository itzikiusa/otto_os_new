package apiclient

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
)

// Source reqwest0.13.5's default classifier permits known-safe protocol NACKs,
// not replay of a fully delivered HTTP/1 request after its response is lost.
// Count server receipts; a logical API response/trace is not a send counter.
func TestHTTPDeliveredEmptyRequestIsNotReplayedAfterLostResponse(t *testing.T) {
	for _, secure := range []bool{false, true} {
		for _, payload := range []string{"", "synthetic-payload"} {
			for _, method := range []string{"POST", "GET"} {
				name := map[bool]string{false: "plain", true: "tls"}[secure] + "/" + map[bool]string{false: "body", true: "empty"}[payload == ""] + "/" + method
				t.Run(name, func(t *testing.T) {
					r := testRepo(t)
					allowLocal(t, r, "w1")
					var delivered atomic.Int32
					var mu sync.Mutex
					var primeAddress, firstAddress string
					handler := http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
						if q.URL.Path == "/prime" {
							mu.Lock()
							primeAddress = q.RemoteAddr
							mu.Unlock()
							_, _ = io.WriteString(w, "ready")
							return
						}
						body, e := io.ReadAll(q.Body)
						if e != nil {
							t.Error(e)
						}
						if string(body) != payload || q.ContentLength != int64(len(payload)) || len(q.TransferEncoding) != 0 {
							t.Error("request framing changed", string(body), q.ContentLength, q.TransferEncoding)
						}
						if q.Method != method || q.Header.Get("Idempotency-Key") != "synthetic-key" {
							t.Error(q.Method, q.Header)
						}
						if delivered.Add(1) == 1 {
							mu.Lock()
							firstAddress = q.RemoteAddr
							mu.Unlock()
						}
						connection, _, e := w.(http.Hijacker).Hijack()
						if e != nil {
							t.Error(e)
							return
						}
						_ = connection.Close()
					})
					server := httptest.NewUnstartedServer(handler)
					if secure {
						server.StartTLS()
					} else {
						server.Start()
					}
					defer server.Close()
					executor := newTestExecutor(t, r, &memorySecrets{values: map[string]string{}})
					verify := !secure
					if _, e := executor.Execute(context.Background(), "w1", "alice", ExecuteRequest{Method: "GET", URL: server.URL + "/prime", VerifySSL: &verify}); e != nil {
						t.Fatal(e)
					}
					_, err := executor.Execute(context.Background(), "w1", "alice", ExecuteRequest{Method: method, URL: server.URL + "/side-effect", VerifySSL: &verify, BodyMode: "raw", Body: payload, Headers: []any{map[string]any{"key": "Idempotency-Key", "value": "synthetic-key"}}})
					mu.Lock()
					prime, first := primeAddress, firstAddress
					mu.Unlock()
					if prime == "" || first != prime {
						t.Fatal("fixture did not use a primed persistent connection", prime, first)
					}
					if count := delivered.Load(); count != 1 {
						t.Errorf("fully delivered %s was replayed: peer received %d requests", method, count)
					}
					if err == nil {
						t.Error("lost response must remain an execution error")
					}
				})
			}
		}
	}
}
