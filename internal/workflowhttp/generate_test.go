package workflowhttp

import (
	"context"
	"errors"
	"net/http/httptest"
	"otto/internal/workflows"
	"strings"
	"testing"
	"time"
)

type fakeGenerationAgent struct {
	calls       int
	cwd, prompt string
	model       *string
	timeout     time.Duration
}

func (f *fakeGenerationAgent) RunAgent(ctx context.Context, prompt, cwd string, model *string, timeout time.Duration) (string, error) {
	f.calls++
	f.cwd = cwd
	f.prompt = prompt
	f.model = model
	f.timeout = timeout
	return "", errors.New("explicit mock unavailable")
}
func TestResidualWorkflowGenerationRealStoreSourceDTOAndMethodFallback(t *testing.T) {
	f := setup(t)
	fake := &fakeGenerationAgent{}
	f.h.o.Generation = fake
	path := "/workspaces/" + f.ws + "/workflows/generate"
	w := req(t, f, "POST", path, `{"description":"  build actual workflow  ","name":"  Named  "}`)
	workflow := decode[workflows.Workflow](t, w)
	if workflow.Name != "Named" || workflow.Description != "build actual workflow" || workflow.Instructions != "" || len(workflow.Graph.Nodes) != 2 || fake.calls != 1 || fake.model != nil || fake.timeout != 120*time.Second {
		t.Fatalf("wrong generated persisted flow %+v %+v", workflow, fake)
	}
	stored, e := f.store.Get(context.Background(), workflow.ID)
	if e != nil || stored.ID != workflow.ID || stored.CreatedBy != f.owner.ID || stored.Graph.Nodes[1].X != 320 {
		t.Fatal(stored, e)
	}
	for _, body := range []string{`{"description":null}`, `{"description":"x","description":"y"}`, `{"description":"x","name":5}`, `{"description":"x","name":null} trailing`} {
		w = req(t, f, "POST", path, body)
		if w.Code != 422 && w.Code != 400 {
			t.Fatal(body, w.Code, w.Body.String())
		}
	}
	before := fake.calls
	w = req(t, f, "POST", path, `{"description":"   "}`)
	if w.Code != 400 || fake.calls != before {
		t.Fatal(w.Code, w.Body.String())
	}
	for _, method := range []string{"GET", "HEAD", "PUT"} {
		w = req(t, f, method, path, "")
		if w.Code != 405 || w.Header().Get("Allow") != "POST" || method == "HEAD" && w.Body.Len() != 0 {
			t.Fatal(method, w.Code, w.Header(), w.Body.String())
		}
	}
	r := httptest.NewRequest("POST", "/api/v1"+path, strings.NewReader(`{"description":"x"}`))
	w = httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	if w.Code != 415 {
		t.Fatal(w.Code, w.Body.String())
	}
}
