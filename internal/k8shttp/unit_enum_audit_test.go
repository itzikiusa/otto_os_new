package k8shttp

import (
	"net/http/httptest"
	"otto/internal/httpjson"
	"otto/internal/k8s"
	"strings"
	"testing"
)

func TestAuditSourceUnitEnumMapKubernetesInstall(t *testing.T) {
	r := httptest.NewRequest("POST", "/api/v1/k8s/install", strings.NewReader(`{"tool":{"k9s":null}}`))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	var got struct {
		Tool k8s.Tool `json:"tool"`
	}
	if !decode(w, r, httpjson.Schema{Name: "InstallReq", Fields: []httpjson.Field{{Name: "tool", Kind: httpjson.Enum, Required: true, Variants: []string{"kubectl", "k9s"}}}}, &got) || got.Tool != k8s.K9sTool {
		t.Fatalf("source-valid install tool rejected/lost: %s status%d tool%q", w.Body.String(), w.Code, got.Tool)
	}
}

func TestAuditSourceUnitEnumMapKubernetesInstallShapesAndControls(t *testing.T) {
	schema := httpjson.Schema{Name: "InstallReq", Fields: []httpjson.Field{{Name: "tool", Kind: httpjson.Enum, Required: true, Variants: []string{"kubectl", "k9s"}}}}
	for _, raw := range []string{`{"tool":"k9s"}`, `[{"k9s":null}]`} {
		r := httptest.NewRequest("POST", "/", strings.NewReader(raw))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		var got struct {
			Tool k8s.Tool `json:"tool"`
		}
		if !decode(w, r, schema, &got) || got.Tool != k8s.K9sTool {
			t.Fatal(raw, w.Code, w.Body.String())
		}
	}
	for _, raw := range []string{`{"tool":null}`, `{"tool":{"unknown":null}}`, `{"tool":{"k9s":true}}`, `{"tool":{"k9s":null,"k9s":null}}`} {
		r := httptest.NewRequest("POST", "/", strings.NewReader(raw))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		var got struct {
			Tool k8s.Tool `json:"tool"`
		}
		wantStatus := 422
		// Preserve existing required-null and duplicate unit-map syntax rejections (400).
		// Enum projection runs only after successful schema validation.
		if raw == `{"tool":null}` || raw == `{"tool":{"k9s":null,"k9s":null}}` {
			wantStatus = 400
		}
		if decode(w, r, schema, &got) || w.Code != wantStatus {
			t.Fatal("validated rejection changed", raw, w.Code, w.Body.String())
		}
	}
}
