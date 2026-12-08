package workflows

import (
	"context"
	"encoding/json"
	"otto/internal/contextengine"
	"otto/internal/issues"
	"otto/internal/product"
	"otto/internal/productrepo"
	"otto/internal/secrets"
	"otto/internal/skillinline"
	"strings"
	"testing"
)

func workflowProductActual(t *testing.T, s *Service, store *Store) *WorkflowProductHost {
	t.Helper()
	repo := productrepo.New(store.db)
	service, e := product.NewService(repo, issues.NewRepository(store.db), secrets.NewFileStore(t.TempDir()))
	if e != nil {
		t.Fatal(e)
	}
	return &WorkflowProductHost{Service: service, Repository: repo}
}
func TestWorkflowProductSourcePromptAndSelection(t *testing.T) {
	skills, e := skillinline.New(contextengine.NewLibrary(t.TempDir()), t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	for _, kind := range []string{"product_analyze", "product_rewrite", "product_plan"} {
		node := Node{ID: "p", Kind: kind, Name: "Story", Params: json.RawMessage(`{"story_id":"","provider":" custom ","model":" model ","instruction":"extra instruction","cwd":"~/repo"}`)}
		if id := ProductStoryID(node.Params, json.RawMessage(`{"story_id":"fallback"}`)); id == nil || *id != "" {
			t.Fatal(id)
		}
		in := AgentTurnInput{WorkflowName: "W", RunID: "1234567", Node: node, Input: json.RawMessage(`{"story_id":"fallback","v":true}`), Home: "/captured", RunCWD: "/run", DefaultProvider: "claude", Files: CreateRunContext(t.TempDir(), "1234567"), Step: 2, Skills: skills}
		context := "actual product context"
		spec, e := BuildProductTurn(in, &context)
		if e != nil {
			t.Fatal(e)
		}
		if spec.Request.Provider != " custom " || spec.Request.CWD != "/captured/repo" || spec.Options.DoneFile == nil || !strings.Contains(spec.Request.Prompt, "# Story context\nactual product context") || !strings.Contains(spec.Request.Prompt, "extra instruction") || !strings.Contains(spec.Request.Prompt, "step2-story.md") {
			t.Fatal(spec)
		}
		spec, e = BuildProductTurn(in, nil)
		if e != nil || !strings.Contains(spec.Request.Prompt, `{"story_id":"fallback","v":true}`) {
			t.Fatal(spec, e)
		}
		huge := strings.Repeat("x", 9000)
		spec, e = BuildProductTurn(in, &huge)
		if e != nil || strings.Contains(spec.Request.Prompt, strings.Repeat("x", 8001)) {
			t.Fatal("context cap", e)
		}
	}
	if id := ProductStoryID(json.RawMessage(`{"story_id":false}`), json.RawMessage(`{"story_id":"input"}`)); id == nil || *id != "input" {
		t.Fatal(id)
	}
}
func TestWorkflowProductActualPersistenceOnlySourceKindsAndTrue(t *testing.T) {
	s, store, _, _ := workflowService(t)
	host := workflowProductActual(t, s, store)
	s.o.Product = host
	ctx := context.Background()
	story, e := host.Repository.CreateStory(ctx, productrepo.NewStory{WorkspaceID: "w", SourceKind: "draft", Title: "Actual story", CreatedBy: "u"})
	if e != nil {
		t.Fatal(e)
	}
	for _, tc := range []struct {
		kind     string
		persist  any
		expected string
	}{{"product_analyze", true, ""}, {"product_rewrite", false, ""}, {"product_rewrite", "true", ""}, {"product_rewrite", true, "suggested"}, {"product_plan", true, "plan"}} {
		raw, _ := json.Marshal(map[string]any{"persist": tc.persist})
		out, e := s.productNodeReply(ctx, Node{ID: "node", Kind: tc.kind, Params: raw}, &story.ID, "session", "actual reply", "actor")
		if e != nil {
			t.Fatal(e)
		}
		fields := bindingFields(out)
		var version string
		_ = json.Unmarshal(fields["version_id"], &version)
		if tc.expected == "" {
			if version != "" {
				t.Fatal(string(out))
			}
		} else {
			row, e := host.Repository.GetVersion(ctx, version)
			if e != nil || row.Kind != tc.expected || row.BodyMD != "actual reply" || row.CreatedBy != "actor" || row.Title != "Workflow "+tc.kind || row.ChangeNotes == nil || *row.ChangeNotes != "from workflow node node" {
				t.Fatal(row, e)
			}
		}
	}
	_, e = store.db.Writer.ExecContext(ctx, `CREATE TRIGGER private_product_write_failure BEFORE INSERT ON product_story_versions BEGIN SELECT RAISE(ABORT,'disk full'); END`)
	if e != nil {
		t.Fatal(e)
	}
	missing := story.ID
	_, e = s.productNodeReply(ctx, Node{ID: "bad", Kind: "product_plan", Params: json.RawMessage(`{"persist":true}`)}, &missing, "session", "reply", "actor")
	if e == nil || !strings.Contains(e.Error(), "the step finished but saving its result as a product version failed:") || !strings.Contains(e.Error(), "disk full") {
		t.Fatal(e)
	}
}

func TestWorkflowProductBorrowedAuthorityRejectsForeignAndUninitialized(t *testing.T) {
	s, store, _, _ := workflowService(t)
	other, foreign, _, _ := workflowService(t)
	host := workflowProductActual(t, s, store)
	if e := host.validate(store.db); e != nil {
		t.Fatal(e)
	}
	wrong := workflowProductActual(t, other, foreign)
	for _, candidate := range []*WorkflowProductHost{nil, {}, wrong, {Service: host.Service, Repository: wrong.Repository}, {Service: wrong.Service, Repository: host.Repository}} {
		if e := candidate.validate(store.db); e == nil {
			t.Fatal("foreign actual Product authority accepted")
		}
	}
	opts := s.o
	opts.Product = host
	if child, e := NewService(opts); e == nil {
		child.Close()
		t.Fatal("Product host without actual owned agent host accepted")
	}
}
