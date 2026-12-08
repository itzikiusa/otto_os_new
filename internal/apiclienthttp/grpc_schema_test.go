//go:build !otto_apiclient_disabled

package apiclienthttp

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"otto/internal/apiclient"
	grpcclient "otto/internal/apiclient/grpc"
	"otto/internal/httpjson"
	"strings"
	"testing"
)

func TestGRPCHTTPSourceFlattenLegacyOptionsAndLimits(t *testing.T) {
	cases := []struct {
		operation, body string
		want            int
	}{
		{"invoke", `{"url":"https://example.test","method":"/Test/Read"}`, 0},
		{"reflect", `{"url":"{{host}}","headers":[{"key":"authorization","value":"{{token}}"}],"environment_id":"env","vars":{"host":"https://example.test"},"confirm_new_host":true}`, 0},
		{"invoke", `{"url":"https://example.test","method":"/Test/Read","body":null}`, 422},
		{"invoke", `{"url":"https://example.test","method":"/Test/Read","headers":null}`, 422},
		{"reflect", `{"url":"https://example.test","headers":[{"value":2}]}`, 422},
		{"invoke", `{"url":"https://example.test","method":"/Test/Read","environment_id":null,"vars":null}`, 0},
		{"describe", `[]`, 0},
		{"describe", `{"proto":null}`, 422},
		{"invoke", `{"URL":"ignored","method":"/Test/Read"}`, 422},
		{"invoke", `{"url":"https://example.test","url":"https://second.test","method":"/Test/Read"}`, 422},
	}
	for _, c := range cases {
		t.Run(c.operation+c.body, func(t *testing.T) {
			r := httptest.NewRequest("POST", "/", strings.NewReader(c.body))
			r.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			m, ok := httpjson.Decode(w, r, grpcSchema(c.operation))
			if c.want == 0 {
				if !ok {
					t.Fatal(w.Code, w.Body.String())
				}
				if c.operation == "invoke" && m["method"] == nil {
					t.Fatal("flatten request field missing")
				}
				return
			}
			if ok || w.Code != c.want {
				t.Fatal(w.Code, w.Body.String())
			}
		})
	}
	f := setupGRPCHTTP(t)
	for _, path := range []string{"/api/v1/workspaces/w/api-client/grpc/describe/", "/api/v1/workspaces/w/api-client/grpc/cache"} {
		if w := call(f.handler, "POST", path, "", `{}`); w.Code != 404 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	w := call(f.handler, "POST", "/api/v1/workspaces/w/api-client/grpc/describe", "", `{"proto":"`+strings.Repeat("x", httpjson.DefaultBodyLimit)+`"}`)
	if w.Code != 413 {
		t.Fatal("body bound differs", w.Code, w.Body.String())
	}
	f.executor.Close()
	if _, e := f.executor.ResolveGRPC(context.Background(), "w", apiclient.Actor{}, "https://example.test", nil, nil, apiclient.GRPCResolutionOptions{}); e == nil {
		t.Fatal("retired executor resolved secrets")
	}
}

func TestGRPCHTTPSourceWrapperResolutionFields(t *testing.T) {
	parse := func(operation, raw string) map[string]json.RawMessage {
		t.Helper()
		request := httptest.NewRequest("POST", "/", strings.NewReader(raw))
		request.Header.Set("Content-Type", "application/json")
		writer := httptest.NewRecorder()
		fields, ok := httpjson.Decode(writer, request, grpcSchema(operation))
		if !ok {
			t.Fatal(writer.Code, writer.Body.String())
		}
		return fields
	}
	old := parse("invoke", `{"url":"https://example.test","method":"/Test/Read"}`)
	var environment *string
	if raw, ok := old["environment_id"]; ok {
		if e := json.Unmarshal(raw, &environment); e != nil {
			t.Fatal(e)
		}
	}
	if environment != nil {
		t.Fatal("legacy environment_id default differs")
	}
	next := parse("reflect", `{"url":"{{host}}","headers":[{"key":"authorization","value":"{{token}}"}],"environment_id":"env","vars":{"host":"https://example.test"},"confirm_new_host":true}`)
	if e := json.Unmarshal(next["environment_id"], &environment); e != nil || environment == nil || *environment != "env" {
		t.Fatal(environment, e)
	}
	var confirmed bool
	if e := json.Unmarshal(next["confirm_new_host"], &confirmed); e != nil || !confirmed {
		t.Fatal(confirmed, e)
	}
	var metadata []grpcclient.KV
	if e := json.Unmarshal(next["headers"], &metadata); e != nil || len(metadata) != 1 || metadata[0].Value != "{{token}}" {
		t.Fatal(metadata, e)
	}
}
