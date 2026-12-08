package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"otto/internal/settings"
	"otto/internal/usage/budget"
	"strings"
	"testing"
)

func TestProductHostActualLauncherBudgetAndSourceBodyExtraction(t *testing.T) {
	f, o := privateProductHost(t)
	r, e := composeProduct(context.Background(), f.store, f.tokens, f.policy, f.bus, o)
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close(context.Background())
	if r.launcher == nil || !r.launcher.UsesService(r.service) {
		t.Fatal("actual source launcher not composed")
	}
	story, e := r.service.CreateDraft(context.Background(), f.session.WorkspaceID, f.owner.ID, nil)
	if e != nil {
		t.Fatal(e)
	}
	if e = settings.New(f.store).Put(context.Background(), budget.SettingsKey, json.RawMessage(`{"enforce":"invalid"}`)); e != nil {
		t.Fatal(e)
	}
	h := dispatchProduct(http.NotFoundHandler(), r)
	base := "/api/v1/workspaces/" + f.session.WorkspaceID + "/product/stories/" + story.Story.ID + "/"
	for _, c := range []struct {
		path, body string
		status     int
	}{{"analyze", `{}`, 400}, {"analyze", `{"agents":[["skill",null,["codex"],null]]}`, 400}, {"analyze", `{"agents":[{"skill":"x","ignored":1e400}]}`, 400}, {"rewrite", `{}`, 400}, {"testcases/generate", `{}`, 400}, {"plan/generate", `{}`, 400}, {"analyze", `{"agents":[{"skill":3}]}`, 422}, {"rewrite", `{"focus":true}`, 422}, {"testcases/generate", `{"model":{}}`, 422}, {"plan/generate", `{"providers":[1]}`, 422}} {
		w := usageHostRequest(h, "POST", base+c.path, c.body, f.token)
		if w.Code != c.status {
			t.Errorf("%+v: %d %s", c, w.Code, w.Body.String())
		}
		if c.status == 400 && !strings.Contains(w.Body.String(), "Budget exceeded") {
			t.Errorf("budget: %d %s", w.Code, w.Body.String())
		}
	}
	if w := usageHostRequest(h, "POST", base+"analyze", "", f.token); w.Code != 415 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := usageHostRequest(h, "POST", base+"rewrite", "", f.token); w.Code != 400 || !strings.Contains(w.Body.String(), "Budget exceeded") {
		t.Fatal(w.Code, w.Body.String())
	}
	if f.manager.LiveCount() != 0 {
		t.Fatal("refused launcher spawned real provider")
	}
}
