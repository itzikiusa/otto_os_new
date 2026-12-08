package githttp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"otto/internal/auth"
	"otto/internal/events"
	"otto/internal/gitservice"
	"otto/internal/httpjson"
	"otto/internal/identity"
	"otto/internal/secrets"
	"otto/internal/workspaces"
	"strings"
	"testing"
)

type gitUnitWire struct {
	Strategy string          `json:"strategy"`
	Op       string          `json:"op"`
	Action   string          `json:"action"`
	Provider string          `json:"provider"`
	Mode     *string         `json:"mode"`
	Side     *string         `json:"side"`
	User     string          `json:"user"`
	Opaque   json.RawMessage `json:"opaque"`
}

func (v gitUnitWire) choice(field string) string {
	switch field {
	case "strategy":
		return v.Strategy
	case "op":
		return v.Op
	case "action":
		return v.Action
	case "provider":
		return v.Provider
	case "mode":
		if v.Mode != nil {
			return *v.Mode
		}
	case "side":
		if v.Side != nil {
			return *v.Side
		}
	}
	return ""
}
func gitUnitRequest(body string) *http.Request {
	r := httptest.NewRequest("POST", "/api/v1/fixture", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	return r
}
func TestGitUnitEnumEveryVariantAndSourceRepresentations(t *testing.T) {
	for _, tc := range []struct {
		name, field        string
		variants           []string
		nullable, optional bool
	}{
		{"MergeBranchReq", "strategy", []string{"merge_commit", "ff", "ff_only", "squash"}, false, false},
		{"PullReq", "mode", []string{"merge", "rebase", "ff_only"}, true, true},
		{"RemoteOpReq", "op", []string{"add", "set_url", "remove"}, false, false},
		{"StageHunkReq", "op", []string{"stage", "unstage", "discard"}, false, false},
		{"NewPrCommentReq", "side", []string{"old", "new"}, true, false},
		{"MergePrReq", "strategy", []string{"merge", "squash", "rebase"}, false, false},
		{"BisectRequest", "op", []string{"start", "good", "bad", "skip", "reset"}, false, false},
		{"PlanCommit", "action", []string{"pick", "squash", "edit"}, false, false},
		{"CreateGitAccountReq", "provider", []string{"github", "bitbucket", "gitlab"}, false, false},
	} {
		for _, variant := range tc.variants {
			for _, mapped := range []bool{false, true} {
				for _, positional := range []bool{false, true} {
					name := tc.name + "/" + variant
					if mapped {
						name += "/map"
					} else {
						name += "/string"
					}
					if positional {
						name += "/sequence"
					}
					t.Run(name, func(t *testing.T) {
						enum, _ := json.Marshal(variant)
						if mapped {
							enum = []byte(`{"` + variant + `":null}`)
						}
						opaque := `{"strategy":{"squash":null},"op":{"skip":null},"mode":{"rebase":null}}`
						user := `{"stage":null}`
						u, _ := json.Marshal(user)
						body := `{"` + tc.field + `":` + string(enum) + `,"user":` + string(u) + `,"opaque":` + opaque + `}`
						if positional {
							body = `[` + string(enum) + `,` + string(u) + `,` + opaque + `]`
						}
						schema := httpjson.Schema{Name: tc.name, Fields: []httpjson.Field{{Name: tc.field, Kind: httpjson.Enum, Required: !tc.nullable, Nullable: tc.nullable, Variants: tc.variants}, stringField("user", true), {Name: "opaque", Kind: httpjson.Value, Required: true}}}
						w := httptest.NewRecorder()
						var got gitUnitWire
						var ok bool
						if tc.optional {
							got, ok = optionalBody[gitUnitWire](w, gitUnitRequest(body), schema)
						} else {
							got, ok = decode[gitUnitWire](w, gitUnitRequest(body), schema)
						}
						if !ok || got.choice(tc.field) != variant || got.User != user || string(got.Opaque) != opaque {
							t.Fatalf("source enum lost:HTTP%d %s choice%q user%q opaque%s", w.Code, w.Body.String(), got.choice(tc.field), got.User, got.Opaque)
						}
					})
				}
			}
		}
	}
}
func gitUnitPlanSchema() httpjson.Schema {
	commit := httpjson.Schema{Name: "PlanCommit", Fields: []httpjson.Field{stringField("sha", true), stringField("subject", true), {Name: "action", Kind: httpjson.Enum, Required: true, Variants: []string{"pick", "squash", "edit"}}}}
	element := httpjson.Field{Kind: httpjson.Struct, Schema: &commit}
	return httpjson.Schema{Name: "InteractivePlan", Fields: []httpjson.Field{stringField("head_sha", true), stringField("onto_sha", true), stringField("base_sha", true), {Name: "commits", Kind: httpjson.Array, Required: true, Element: &element}}}
}
func TestGitUnitEnumNestedPlanKnownStructsOnly(t *testing.T) {
	for _, body := range []string{
		`{"head_sha":"h","onto_sha":"o","base_sha":"b","commits":[{"sha":"s","subject":"{\"edit\":null}","action":{"squash":null},"ignored":{"action":{"bogus":null},"huge":1e999,"text":"\ud800"}}]}`,
		`["h","o","b",[["s","{\"edit\":null}",{"squash":null}]]]`,
		`{"head_sha":"h","onto_sha":"o","base_sha":"b","commits":[["s","{\"edit\":null}","squash"]]}`,
	} {
		w := httptest.NewRecorder()
		got, ok := decode[gitservice.InteractivePlan](w, gitUnitRequest(body), gitUnitPlanSchema())
		if !ok || len(got.Commits) != 1 || got.Commits[0].Action != "squash" || got.Commits[0].Subject != `{"edit":null}` {
			t.Fatal(w.Code, w.Body.String(), got)
		}
	}
}
func TestGitUnitEnumRejectionsRemainOwningSchemaErrors(t *testing.T) {
	schema := httpjson.Schema{Name: "MergeBranchReq", Fields: []httpjson.Field{stringField("source", true), stringField("target", true), {Name: "strategy", Kind: httpjson.Enum, Default: true, Variants: []string{"merge_commit", "ff", "ff_only", "squash"}}, {Name: "auto_stash", Kind: httpjson.Bool, Default: true}}}
	for _, body := range []string{
		`{"source":"a","target":"b","strategy":null}`, `{"source":"a","target":"b","strategy":{"squash":1}}`, `{"source":"a","target":"b","strategy":{"unknown":null}}`, `{"source":"a","target":"b","strategy":{"squash":null,"ff":null}}`, `{"source":"a","target":"b","strategy":{"squash":null,"squash":null}}`, `{"source":"a","target":"b","strategy":"ff","strategy":"squash"}`, `{"source":"a","target":"b","strategy":{"unknown":null},"later":[}`, `["a","b",{"squash":null},false,42]`,
	} {
		_, expected := httpjson.Parse([]byte(body), schema)
		if expected == nil {
			t.Fatal("invalid test vector", body)
		}
		w := httptest.NewRecorder()
		_, ok := decode[struct {
			Source, Target, Strategy string
			AutoStash                bool `json:"auto_stash"`
		}](w, gitUnitRequest(body), schema)
		if ok || w.Code != expected.Status || w.Body.String() != expected.Message {
			t.Fatalf("error precedence changed:got%d %q want%d %q", w.Code, w.Body.String(), expected.Status, expected.Message)
		}
	}
	// Option null/missing remain nil, explicit unit-map values remain Some.
	schema = httpjson.Schema{Name: "PullReq", Fields: []httpjson.Field{{Name: "mode", Kind: httpjson.Enum, Nullable: true, Default: true, Variants: []string{"merge", "rebase", "ff_only"}}}}
	for _, body := range []string{`{}`, `{"mode":null}`, `[]`, `[null]`} {
		w := httptest.NewRecorder()
		v, ok := optionalBody[gitUnitWire](w, gitUnitRequest(body), schema)
		if !ok || v.Mode != nil {
			t.Fatal(w.Code, w.Body.String(), v)
		}
	}
	r := gitUnitRequest(`{"mode":{"bad":false}}`)
	r.Header.Set("Content-Type", "text/plain")
	w := httptest.NewRecorder()
	v, ok := optionalBody[gitUnitWire](w, r, schema)
	if !ok || v.Mode != nil {
		t.Fatal("nonJSON optional body interpreted", w.Code, w.Body.String())
	}
}

func gitUnitHTTPFixture(t *testing.T) *Handler {
	t.Helper()
	ctx := context.Background()
	db, e := featureTemplate.Clone(ctx, t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { db.Close() })
	user, e := identity.New(db).Create(ctx, "enum-root", "private", "Root", true)
	if e != nil {
		t.Fatal(e)
	}
	bus, e := events.NewBus(8)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(bus.Close)
	h, e := New(Options{WatchOpen: func([]string, func(gitservice.WatchBatch)) (gitservice.WatchStream, error) {
		t.Error("unexpected native watcher admission")
		return nil, gitservice.ErrWatchUnavailable
	}, Store: gitservice.NewStore(db), Workspaces: workspaces.New(db), Secrets: secrets.NewFileStore(t.TempDir()), Events: bus, Policy: NewPolicy(db, func(*http.Request, auth.Context, string) error { return nil }), Resolve: func(*http.Request) (auth.Context, error) {
		return auth.Context{RealUser: user, EffectiveUser: user}, nil
	}})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(h.Close)
	return h
}
func TestGitUnitEnumActualHTTPMapsAndSourcePositionalDefaults(t *testing.T) {
	h := gitUnitHTTPFixture(t)
	for _, tc := range []struct {
		path, body string
		want       int
	}{
		{"merge", `{"source":"a","target":"b","strategy":{"squash":null}}`, 404},
		{"merge", `["a","b",{"squash":null}]`, 404}, {"merge", `["a","b"]`, 404},
		{"pull", `{"mode":{"rebase":null}}`, 404}, {"pull", `[true,{"ff_only":null}]`, 404}, {"pull", `[]`, 404},
		{"remotes", `{"op":{"remove":null},"name":"origin"}`, 404}, {"remotes", `[{"remove":null},"origin"]`, 404},
		{"stage-hunk", `{"path":"file","hunk_index":0,"hunk_header":"@@","op":{"stage":null}}`, 404}, {"stage-hunk", `["file",0,"@@","",null,{"stage":null}]`, 404},
		{"bisect", `{"op":{"good":null}}`, 404}, {"bisect", `[{"good":null},null,null,null]`, 404},
		{"rebase/plan", `["h","o","b",[["s","subject",{"edit":null}]]]`, 404},
		{"prs/1/comments", `{"body":"comment","side":{"old":null}}`, 404}, {"prs/1/comments", `["comment",null,null,null,{"old":null}]`, 404},
		{"prs/1/merge", `{"strategy":{"rebase":null}}`, 404}, {"prs/1/merge", `[]`, 404},
		{"merge", `{"source":"a","target":"b","strategy":{"wat":null}}`, 422},
	} {
		w := httptest.NewRecorder()
		r := gitUnitRequest(tc.body)
		r.URL.Path = "/api/v1/repos/absent/" + tc.path
		h.ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Fatalf("%s body%s:HTTP%d want%d %s", tc.path, tc.body, w.Code, tc.want, w.Body.String())
		}
	}
	for _, body := range []string{`{"provider":{"github":null},"label":"enum","username":"user","token":"private"}`, `[{"gitlab":null},"enum","user","private",null,null]`} {
		w := httptest.NewRecorder()
		r := gitUnitRequest(body)
		r.URL.Path = "/api/v1/git/accounts"
		h.ServeHTTP(w, r)
		if w.Code != 200 {
			t.Fatal("source GitProvider map", w.Code, w.Body.String())
		}
	}
}
