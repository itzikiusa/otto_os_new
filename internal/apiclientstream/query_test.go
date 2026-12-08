package apiclientstream

import (
	"strings"
	"testing"
)

func TestStreamSourceQueryFormAndRequiredWorkspace(t *testing.T) {
	for _, c := range []struct{ raw, want, err string }{{"workspace_id=a;b", "a;b", ""}, {"workspace_id=%", "%", ""}, {"workspace_id=%FF", "�", ""}, {"workspace_id=a+b", "a b", ""}, {"workspace_id=", "", ""}, {"x=1", "", "missing field `workspace_id`"}, {"workspace_id=a&workspace_id=b", "", "duplicate field `workspace_id`"}} {
		got, err := parseWorkspaceQuery(c.raw)
		if c.err != "" {
			if err == nil || !strings.Contains(err.Error(), c.err) {
				t.Fatal(c, got, err)
			}
		} else if err != nil || got != c.want {
			t.Fatal(c, got, err)
		}
	}
}
