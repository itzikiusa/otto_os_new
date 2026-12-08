package protocol

import (
	"strings"
	"testing"
)

func TestSourcePluginCodecManifestStringsAndPositionalDefaults(t *testing.T) {
	for _, raw := range []string{`{"slug":"a","name":"\ud800","exec":["x"]}`, `{"slug":"a","name":"A","exec":["\udc00"]}`, "{\"slug\":\"a\",\"name\":\"\xff\",\"exec\":[\"x\"]}"} {
		if _, e := ParseManifest([]byte(raw)); e == nil {
			t.Errorf("source string decoding accepted malformed Unicode: %q", raw)
		}
	}
	m, e := ParseManifest([]byte(`["a","A","box","","",["x"]]`))
	if e != nil || m.Slug != "a" || m.Name != "A" || m.UI != nil || m.Health != nil {
		t.Fatalf("source positional/default fields: %+v %v", m, e)
	}
	m, e = ParseManifest([]byte(`{"slug":"a","name":"café 😀","exec":["x"],"future":{"value":"\ud800","huge":1e400}}`))
	if e != nil || m.Name != "café 😀" {
		t.Fatal("source unknown IgnoredAny drift", m, e)
	}
}
func TestSourcePluginCodecStreamingErrorOrder(t *testing.T) {
	for _, tc := range []struct{ raw, want string }{
		{`{"slug":"a","name":"A","exec":["x"],"name":]}`, "duplicate field `name`"},
		{`{"name":false,"slug":"a","exec":["x"],"future":]}`, "invalid type: boolean `false`, expected a string"},
		{`{"slug":"a","exec":["x"]}`, "missing field `name`"},
	} {
		_, e := ParseManifest([]byte(tc.raw))
		if e == nil || !strings.Contains(e.Error(), tc.want) {
			t.Errorf("source error precedence: %s => %v, want %s", tc.raw, e, tc.want)
		}
	}
}
func TestSourcePluginCodecAgentRequestDefaultsAndStreaming(t *testing.T) {
	req, e := ParseAgentRunRequest([]byte(`["full prompt"]`))
	if e != nil || req.Prompt != "full prompt" || req.Cwd != nil || req.Model != nil || req.Provider != nil {
		t.Fatal("source default positional Option fields", req, e)
	}
	for _, tc := range []struct{ raw, want string }{
		{`{"prompt":"\ud800"}`, "unexpected end of hex escape"},
		{`{"prompt":"p","prompt":]}`, "duplicate field `prompt`"},
		{`{"prompt":false,"future":]}`, "invalid type: boolean `false`, expected a string"},
	} {
		_, e = ParseAgentRunRequest([]byte(tc.raw))
		if e == nil || !strings.Contains(e.Error(), tc.want) {
			t.Errorf("source agent request: %s => %v want%s", tc.raw, e, tc.want)
		}
	}
}
