package httpapi

import (
	"context"
	"otto/internal/access"
	"testing"
)

func TestPluginGrantSourceNestedKnownFieldsAndPositionalEntries(t *testing.T) {
	f := newFixture(t)
	for _, body := range []string{
		`{"grants":[{"feature":"fixture","Feature":"wrong","capability":"view","Capability":"admin"}]}`,
		`{"grants":[["fixture","view"]]}`,
		`[[["fixture","view"]]]`,
	} {
		res := f.request(t, "PUT", "/api/v1/users/"+f.member+"/plugin-grants", f.rootToken, []byte(body))
		data := read(t, res)
		if res.StatusCode != 200 {
			t.Errorf("source valid request %s rejected: %d %s", body, res.StatusCode, data)
			continue
		}
		got, err := f.grants.PluginGrantsFor(context.Background(), f.member)
		if err != nil || len(got) != 1 || got[0].Plugin != "fixture" || got[0].Capability != access.View {
			t.Errorf("source exact fields/tuple: %#v %v", got, err)
		}
	}
}
