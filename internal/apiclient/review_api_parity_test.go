package apiclient

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
)

// Source 1f2ef541 engine/send.rs: default only when Content-Type is absent.
func TestReviewAPIContentTypePresence(t *testing.T) {
	for _, mode := range []string{"json", "graphql", "form"} {
		for _, values := range [][]string{{""}, {"", "application/custom"}} {
			t.Run(mode+"/"+string(rune('0'+len(values))), func(t *testing.T) {
				rows := []any{}
				for i, value := range values {
					key := "content-type"
					if i > 0 {
						key = "CONTENT-TYPE"
					}
					rows = append(rows, map[string]any{"key": key, "value": value, "enabled": true})
				}
				seen := make(chan []string, 1)
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
					seen <- append([]string(nil), q.Header.Values("Content-Type")...)
					_, _ = io.Copy(io.Discard, q.Body)
					w.WriteHeader(http.StatusNoContent)
				}))
				defer server.Close()
				req, err := buildRequest(context.Background(), ExecuteRequest{Method: "POST", BodyMode: mode, Body: "{}", Headers: rows}, nil, server.URL)
				if err != nil {
					t.Fatal(err)
				}
				if got := req.Header.Values("Content-Type"); !reflect.DeepEqual(got, values) {
					t.Errorf("builder Content-Type = %#v, want %#v", got, values)
				}
				response, err := server.Client().Do(req)
				if err != nil {
					t.Fatal(err)
				}
				response.Body.Close()
				if got := <-seen; !reflect.DeepEqual(got, values) {
					t.Errorf("wire Content-Type = %#v, want %#v", got, values)
				}
			})
		}
	}
}

func TestReviewAPIContentTypeDefaults(t *testing.T) {
	for _, mode := range []string{"json", "graphql", "form"} {
		req, err := buildRequest(context.Background(), ExecuteRequest{Method: "POST", BodyMode: mode, Body: "{}"}, nil, "http://fixture.invalid")
		if err != nil {
			t.Fatal(err)
		}
		want := "application/json"
		if mode == "form" {
			want = "application/x-www-form-urlencoded"
		}
		if got := req.Header.Values("Content-Type"); !reflect.DeepEqual(got, []string{want}) {
			t.Errorf("%s default = %#v", mode, got)
		}
	}
}
