package mcpstdio

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"otto/internal/orderedjson"
)

func TestToolsEnabledCanonicalCatalogSchemaEquivalence(t *testing.T) {
	var enabled []string
	for _, spec := range nativeGovernedSpecs() {
		enabled = append(enabled, spec["name"].(string))
	}
	raw, _ := json.Marshal(map[string]any{"enabled": enabled, "ui_granted": true})
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/mcp/otto-server/enabled":
			w.Write(raw)
		case "/api/v1/mcp/gateway/tools":
			io.WriteString(w, `{"tools":[]}`)
		default:
			t.Errorf("unexpected catalog HTTP %s", r.URL)
			http.NotFound(w, r)
		}
	}))
	defer peer.Close()
	c := newToolsContext(privateToolsHTTP(t, peer), io.Discard)
	listed, err := c.listTools(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]any{}
	for _, tool := range listed {
		name := serverString(tool, "name")
		if byName[name] != nil {
			t.Errorf("duplicate session tool %s", name)
		}
		byName[name] = tool
	}
	for _, spec := range nativeGovernedSpecs() {
		name := "otto_" + strings.TrimPrefix(spec["name"].(string), "otto.")
		got := byName[name]
		if got == nil {
			t.Errorf("enabled control-plane tool %s has no canonical session projection", spec["name"])
			continue
		}
		// Compare decoded JSON: key order does not change accepted schema.
		a, _ := orderedjson.Marshal(serverValue(got, "inputSchema"))
		b, _ := orderedjson.Marshal(spec["inputSchema"])
		var actual, want any
		json.Unmarshal(a, &actual)
		json.Unmarshal(b, &want)
		if !reflect.DeepEqual(actual, want) {
			t.Errorf("canonical schema differs for %s: actual=%s want=%s", name, a, b)
		}
	}
}

func TestToolsCanonicalPRReviewAcceptsBothNumberSpellings(t *testing.T) {
	for _, key := range []string{"number", "pr_number"} {
		t.Run(key, func(t *testing.T) {
			var invokes, direct atomic.Int32
			peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/v1/mcp/otto-server/enabled":
					io.WriteString(w, `{"enabled":["otto.list_pr_reviews"]}`)
				case "/api/v1/mcp/otto-tools/invoke":
					invokes.Add(1)
					raw, _ := io.ReadAll(r.Body)
					request, err := orderedjson.Decode(raw)
					if err != nil {
						t.Error(err)
					}
					if serverString(request, "tool") != "otto.list_pr_reviews" {
						t.Errorf("wrong canonical tool %s", raw)
					}
					if serverValue(serverValue(request, "arguments"), key) == nil {
						t.Errorf("lost accepted number argument %s", raw)
					}
					io.WriteString(w, `{"decision":"allowed","executed":true,"content":[{"id":"review-fixture"}]}`)
				case "/api/v1/mcp/tool-calls":
					w.WriteHeader(204)
				default:
					direct.Add(1)
					http.Error(w, "unexpected direct native endpoint", 500)
				}
			}))
			defer peer.Close()
			c := newToolsContext(privateToolsHTTP(t, peer), io.Discard)
			message := toolsValue(t, `{"id":1,"method":"tools/call","params":{"name":"otto_list_pr_reviews","arguments":{"repo_id":"01ARZ3NDEKTSV4RRFFQ69G5FAV","`+key+`":7}}}`)
			response, err := c.handle(context.Background(), message, "private-test")
			if err != nil {
				t.Fatal(err)
			}
			c.drainAudit(context.Background())
			result := serverValue(response, "result")
			failed, _ := serverValue(result, "isError").(bool)
			if failed || invokes.Load() != 1 || direct.Load() != 0 {
				raw, _ := orderedjson.Marshal(response)
				t.Fatalf("accepted canonical argument did not reach invoke once: invokes=%d direct=%d %s", invokes.Load(), direct.Load(), raw)
			}
		})
	}
}
