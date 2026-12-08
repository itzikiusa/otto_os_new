package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"otto/internal/skillmodel"
	"otto/internal/skillrepo"
	"otto/internal/workspaces"
	"testing"
)

func TestIntegratedSkillsMountedGoldenAndActualReviewReads(t *testing.T) {
	f := integrated(t, nil)
	root, token := seedAccount(t, f, "skills-mounted-root", true)
	ws, e := workspaces.New(f.store).Create(context.Background(), "Actual Skills mount", t.TempDir(), root.ID)
	if e != nil {
		t.Fatal(e)
	}
	path := "/api/v1/workspaces/" + ws.ID + "/golden-tasks"
	status(t, call(t, f.app.handler, "GET", path, "", "", nil), 401)
	w := call(t, f.app.handler, "POST", path, `{"name":" Mounted golden task ","prompt":"This is fixture data; never execute a provider"}`, token, nil)
	status(t, w, 200)
	var golden skillmodel.GoldenTask
	if e = json.Unmarshal(w.Body.Bytes(), &golden); e != nil {
		t.Fatal(e)
	}
	if golden.ID == "" || golden.Name != "Mounted golden task" || golden.WorkspaceID != ws.ID {
		t.Fatal(golden)
	}
	actual, e := skillrepo.NewGoldenTasks(f.store).Get(context.Background(), golden.ID)
	if e != nil || actual.Name != golden.Name {
		t.Fatal(actual, e)
	}
	w = call(t, f.app.handler, "PUT", "/api/v1/golden-tasks/"+golden.ID, `{"name":"Updated mounted golden","prompt":"Still no provider execution"}`, token, nil)
	status(t, w, 200)
	w = call(t, f.app.handler, "GET", "/api/v1/golden-tasks/"+golden.ID, "", token, nil)
	status(t, w, 200)
	if e = json.Unmarshal(w.Body.Bytes(), &actual); e != nil || actual.Name != "Updated mounted golden" {
		t.Fatal(actual, e)
	}
	w = call(t, f.app.handler, "GET", "/api/v1/workspaces/"+ws.ID+"/skill-reviews", "", token, nil)
	status(t, w, 200)
	var reviews []skillmodel.SkillReview
	if e = json.Unmarshal(w.Body.Bytes(), &reviews); e != nil || reviews == nil || len(reviews) != 0 {
		t.Fatal("actual SkillReview empty array", reviews, e)
	}
	status(t, call(t, f.app.handler, "GET", "/api/v1/skill-evaluations/unavailable", "", token, nil), 404)
	w = call(t, f.app.handler, "POST", "/api/v1/workspaces/%73cratch/skill-reviews", "{", token, nil)
	status(t, w, 404)
	if w.Body.Len() != 0 {
		t.Fatal("source scratch denial must be empty", w.Body.String())
	}
	f.app.Close()
	status(t, call(t, f.app.handler, "GET", path, "", token, nil), http.StatusServiceUnavailable)
	if _, e = skillrepo.NewGoldenTasks(f.store).Get(context.Background(), golden.ID); e != nil {
		t.Fatal("app closed borrowed Store", e)
	}
}

func TestIntegratedSkillsEvalMountedActualRuntimeAndShutdown(t *testing.T) {
	f := integrated(t, nil)
	root, token := seedAccount(t, f, "skills-eval-mounted-root", true)
	ws, err := workspaces.New(f.store).Create(context.Background(), "Mounted Eval", t.TempDir(), root.ID)
	if err != nil {
		t.Fatal(err)
	}
	path := "/api/v1/workspaces/" + ws.ID + "/skill-evaluations"
	status(t, call(t, f.app.handler, "GET", path, "", "", nil), 401)
	w := call(t, f.app.handler, "GET", path, "", token, nil)
	status(t, w, 200)
	var evaluations []skillmodel.SkillEval
	if err = json.Unmarshal(w.Body.Bytes(), &evaluations); err != nil || evaluations == nil || len(evaluations) != 0 {
		t.Fatal(w.Body.String(), err)
	}
	w = call(t, f.app.handler, "GET", "/api/v1/settings/skill-eval", "", token, nil)
	status(t, w, 200)
	var config skillmodel.SkillEvalConfig
	if err = json.Unmarshal(w.Body.Bytes(), &config); err != nil {
		t.Fatal(err)
	}
	if f.app.skillsEval == nil || f.app.skillsEval.runtime == nil || !f.app.skillsEval.runtime.UsesStore(f.store) || !f.app.skillsEval.runtime.UsesEvents(f.app.eventBus) {
		t.Fatal("mounted Eval must retain the actual same-state runtime")
	}
	config.Iterations = 3
	raw, err := json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	status(t, call(t, f.app.handler, "PUT", "/api/v1/settings/skill-eval", string(raw), token, nil), 200)
	storedConfig, err := f.app.skillsEval.runtime.Config(context.Background())
	if err != nil || storedConfig.Iterations != 3 {
		t.Fatal(storedConfig, err)
	}
	f.app.Close()
	status(t, call(t, f.app.handler, "GET", path, "", token, nil), http.StatusServiceUnavailable)
	if _, err = workspaces.New(f.store).Get(context.Background(), ws.ID); err != nil {
		t.Fatal("closed borrowed state", err)
	}
}
