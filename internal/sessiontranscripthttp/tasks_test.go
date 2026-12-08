package sessiontranscripthttp

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"otto/internal/access"
	"otto/internal/activitymodel"
	"otto/internal/activityrepo"
	"otto/internal/events"
	"strings"
	"testing"
)

func TestCreateTaskActualSQLTrailEventsAndSanitization(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	access.NewGrantsRepo(f.store).SetGrants(ctx, f.users["owner"].ID, []access.Grant{{Feature: access.Agents, Capability: access.Edit}})
	sub := f.bus.Subscribe()
	defer sub.Close()
	call := func(raw string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/api/v1/sessions/"+f.row.ID+"/tasks", strings.NewReader(raw))
		r.Header.Set("X-Fixture-User", "owner")
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		f.handler.ServeHTTP(w, r)
		return w
	}
	raw, _ := json.Marshal(map[string]string{"title": "  review\n the\tfixture\x00  ", "description": strings.Repeat("界", 4002)})
	w := call(string(raw))
	var task activitymodel.AgentTask
	json.Unmarshal(w.Body.Bytes(), &task)
	if w.Code != 200 || task.Title != "review the fixture" || task.Source != "user" || !task.NudgePending || task.Description == nil || len([]rune(*task.Description)) != 4000 {
		t.Fatalf("task %d %s", w.Code, w.Body.String())
	}
	tasks, e := activityrepo.New(f.store).ListTasks(ctx, f.row.ID)
	if e != nil || len(tasks) != 1 || tasks[0].ID != task.ID {
		t.Fatal(tasks, e)
	}
	first, e := sub.TryRecv()
	if e != nil {
		t.Fatal(e)
	}
	if _, ok := first.(events.TasksUpdated); !ok {
		t.Fatal(first)
	}
	second, e := sub.TryRecv()
	if e != nil {
		t.Fatal(e)
	}
	trail, ok := second.(events.TrailAppended)
	if !ok || trail.Event.Source != activitymodel.TrailSourceUser || trail.Event.Summary != "Board task added: review the fixture" {
		t.Fatal(second)
	}
	w = call(`["sequence title"]`)
	if w.Code != 200 {
		t.Fatalf("default sequence description %d %s", w.Code, w.Body.String())
	}
	for _, tt := range []struct {
		raw     string
		status  int
		message string
	}{{`{"title":"\n\t\u0000"}`, 400, "title is required"}, {`{"title":"` + strings.Repeat("界", 501) + `"}`, 400, "title is too long"}, {`{"description":"missing title"}`, 422, "missing field"}, {`{"title":"one","title":"two"}`, 422, "duplicate field"}} {
		w = call(tt.raw)
		if w.Code != tt.status || !strings.Contains(w.Body.String(), tt.message) {
			t.Fatalf("%d %s", w.Code, w.Body.String())
		}
	}
}
