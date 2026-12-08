package mcphttp

import (
	"context"
	"otto/internal/orderedjson"
	"otto/internal/settings"
	"testing"
)

func TestSessionAttachSourceFourSettingFormsAndHTTPAuthority(t *testing.T) {
	t.Parallel()
	for _, test := range []struct{ name, raw, want string }{
		{"absent", "", `{"ws":false}`}, {"true", "true", `{"ws":false}`}, {"false", "false", `{"ws":true,"other":false}`}, {"map", `{"ws":false,"other":false,"unknown":"source-retained"}`, `{"ws":true,"other":false,"unknown":"source-retained"}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newOutwardFixture(t)
			ctx := context.Background()
			repo := settings.New(f.store)
			if _, err := f.store.Writer.Exec(`INSERT INTO workspaces(id,name,root_path,created_at) VALUES('other','Other','/outside-other','2026-01-01T00:00:00Z')`); err != nil {
				t.Fatal(err)
			}
			if test.raw != "" {
				if err := repo.Put(ctx, settings.OttoMCPEnabledKey, []byte(test.raw)); err != nil {
					t.Fatal(err)
				}
			}
			enabled := "true"
			if test.name == "absent" || test.name == "true" {
				enabled = "false"
			}
			w := f.send(t, f.tokens["root"], "PATCH", "/api/v1/workspaces/ws/mcp/session-attach", `{"enabled":`+enabled+`}`, "application/json")
			if w.Code != 200 {
				t.Fatal(w.Code, w.Body.String())
			}
			raw, err := repo.Get(ctx, settings.OttoMCPEnabledKey)
			if err != nil {
				t.Fatal(err)
			}
			// Compare values without imposing Go map order on source ordered conversion.
			want, _ := orderedjson.Decode([]byte(test.want))
			got, _ := orderedjson.Decode(raw)
			wo := want.(*orderedjson.Object)
			goj := got.(*orderedjson.Object)
			if wo.Len() != goj.Len() {
				t.Fatal(string(raw))
			}
			wo.Range(func(k string, v any) bool {
				value, ok := goj.Get(k)
				if !ok || value != v {
					t.Fatal(k, value, v)
				}
				return true
			})
			w = f.send(t, f.tokens["viewer"], "GET", "/api/v1/workspaces/ws/mcp/session-attach", "", "")
			if w.Code != 200 {
				t.Fatal(w.Code, w.Body.String())
			}
			for _, who := range []string{"viewer", "outsider"} {
				w = f.send(t, f.tokens[who], "PATCH", "/api/v1/workspaces/ws/mcp/session-attach", `{"enabled":false}`, "application/json")
				if w.Code != 403 {
					t.Fatal(who, w.Code, w.Body.String())
				}
			}
			w = f.send(t, f.tokens["root"], "PATCH", "/api/v1/workspaces/ws/mcp/session-attach", `{"enabled":null}`, "application/json")
			if w.Code != 422 {
				t.Fatal(w.Code, w.Body.String())
			}
		})
	}
}
