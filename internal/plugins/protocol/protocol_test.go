package protocol

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
)

func TestShippedManifestAndGoUseSameContract(t *testing.T) {
	for _, slug := range []string{"dora-metrics", "team-performance"} {
		raw, err := os.ReadFile("testdata/" + slug + ".json")
		if err != nil {
			t.Fatal(err)
		}
		m, err := ParseManifest(raw)
		if err != nil {
			t.Fatal(err)
		}
		if m.Slug != slug || m.Icon != "gauge" || m.Health == nil || *m.Health != "/health" || m.UI == nil || *m.UI != "ui" {
			t.Fatalf("manifest not preserved: %#v", m)
		}
	}
	m, err := ParseManifest([]byte(`{"slug":"go-example","name":"Go","exec":["./plugin"],"language":"go"}`))
	if err != nil {
		t.Fatal(err)
	}
	if m.Icon != "box" || m.Version != "" || m.Description != "" || m.UI != nil || m.HealthPath() != "/health" {
		t.Fatalf("bad defaults: %#v", m)
	}
}

func TestManifestRejectsInvalidSchemas(t *testing.T) {
	for _, raw := range []string{
		`null`, `[]`, `{}`, `{"slug":"a","exec":["x"]}`, `{"slug":"a","name":"A"}`,
		`{"slug":"a","name":"A","exec":[]}`, `{"slug":"a","name":"A","exec":null}`,
		`{"slug":"A","name":"A","exec":["x"]}`, `{"slug":"a/b","name":"A","exec":["x"]}`,
		`{"slug":"a","name":null,"exec":["x"]}`, `{"slug":"a","name":"A","exec":[null]}`,
		`{"slug":"a","name":"A","exec":["x"],"icon":null}`,
		`{"slug":"a","name":"A","exec":["x"],"ui":false}`,
		`{"slug":"a","slug":"b","name":"A","exec":["x"]}`,
		`{"slug":"a","name":"A","exec":["x"]} {}`,
	} {
		if _, err := ParseManifest([]byte(raw)); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
	for _, s := range []string{"", "-a", "A", "é", "a_b", "a.b", strings.Repeat("a", 65)} {
		if ValidSlug(s) {
			t.Errorf("accepted slug %q", s)
		}
	}
	if !ValidSlug(strings.Repeat("a", 64)) || !ValidSlug("a-2") {
		t.Fatal("rejected valid slug")
	}
}

func TestManifestPreservesSourcePermissiveFields(t *testing.T) {
	m, err := ParseManifest([]byte(`{"slug":"a","name":"","exec":[""],"ui":null,"health":"","future":123}`))
	if err != nil {
		t.Fatal(err)
	}
	if m.HealthPath() != "" || m.UI != nil || m.Exec[0] != "" {
		t.Fatalf("source fields normalized unexpectedly: %#v", m)
	}
}

func TestEnvironmentOverlaysReservedVariablesOnly(t *testing.T) {
	e := Environment{Slug: "fixture", Port: 42001, Token: "secret", HostAPI: "http://127.0.0.1:7700/api/v1/plugin-host", DataDir: "/tmp/plugin data"}
	got, err := e.Apply([]string{"PATH=/bin", "OTTO_PLUGIN_TOKEN=stale", "OTTO_PLUGIN_TOKEN=duplicate", "OTTO_TP_DAEMON_TOKEN=user-token"})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"PATH=/bin", "OTTO_TP_DAEMON_TOKEN=user-token", "OTTO_PLUGIN_SLUG=fixture", "OTTO_PLUGIN_PORT=42001", "OTTO_PLUGIN_TOKEN=secret", "OTTO_HOST_API=http://127.0.0.1:7700/api/v1/plugin-host", "OTTO_PLUGIN_DATA_DIR=/tmp/plugin data"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("env = %#v", got)
	}
	e.Slug = "../escape"
	if _, err := e.Apply(nil); err == nil {
		t.Fatal("invalid slug accepted")
	}
	e.Slug = "fixture"
	e.Port = 0
	if _, err := e.Apply(nil); err == nil {
		t.Fatal("unallocated port accepted")
	}
}

func TestWireTypesPreserveNullsAndHideSidecarToken(t *testing.T) {
	row := AdminRecord{Record: Record{Slug: "a", Exec: []string{"x"}, Token: "DO-NOT-SERIALIZE"}}
	raw, err := json.Marshal(row)
	if err != nil {
		t.Fatal(err)
	}
	var obj map[string]any
	if err = json.Unmarshal(raw, &obj); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"slug", "name", "icon", "version", "description", "source", "exec", "ui_dir", "health", "enabled", "installed_at", "running", "last_error"} {
		if _, ok := obj[key]; !ok {
			t.Errorf("missing %s", key)
		}
	}
	if strings.Contains(string(raw), "DO-NOT-SERIALIZE") || obj["ui_dir"] != nil || obj["last_error"] != nil {
		t.Fatalf("bad record serialization: %s", raw)
	}
	req, err := ParseAgentRunRequest([]byte(`{"prompt":"-free text","provider":"codex","cwd":null,"model":""}`))
	if err != nil {
		t.Fatal(err)
	}
	if req.Prompt != "-free text" || req.Provider == nil || *req.Provider != "codex" || req.Cwd != nil || req.Model == nil || *req.Model != "" {
		t.Fatalf("bad agent request %#v", req)
	}
	for _, bad := range []string{`{}`, `{"prompt":null}`, `{"prompt":"ok","provider":3}`} {
		if _, err := ParseAgentRunRequest([]byte(bad)); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}

func TestPermissionAndProtocolLimits(t *testing.T) {
	for method, want := range map[string]string{"GET": "view", "HEAD": "edit", "OPTIONS": "edit", "POST": "edit", "DELETE": "edit"} {
		if got := RequiredCapability(method); got != want {
			t.Errorf("%s: %s", method, got)
		}
	}
	if RequestBodyLimit != 16*1024*1024 || ResponseBodyLimit != 64*1024*1024 {
		t.Fatal("proxy bounds changed")
	}
	if ProxyConnectTimeout.Seconds() != 2 || ProxyTimeout.Seconds() != 60 || ClaudeRunTimeout.Seconds() != 180 || CodexRunTimeout.Seconds() != 600 {
		t.Fatal("deadlines changed")
	}
}
