package k8s

import (
	"context"
	"testing"
)

func TestDiscoveryWorkerCannotPickAnotherClusterServer(t *testing.T) {
	v, err := ParseJSON(`{"clusters":[{"name":"primary","cluster":{"server":"https://127.0.0.1:1"}},{"name":"other","cluster":{"server":"https://127.0.0.1:2"}}],"contexts":[{"name":"fixture","context":{"cluster":"primary"}}]}`)
	if err != nil {
		t.Fatal(err)
	}
	for _, invalid := range [][]DiscoveryLink{nil, {{ServerIndex: -2}}, {{ServerIndex: 1}}, {{ServerIndex: 2}}} {
		rows, ok := projectConfigView(context.Background(), v, "/private/fixture/config", func(context.Context, DiscoveryFacts) ([]DiscoveryLink, bool) {
			return invalid, true
		})
		if ok || rows != nil {
			t.Fatalf("used an invalid worker response: %#v", invalid)
		}
	}
}
