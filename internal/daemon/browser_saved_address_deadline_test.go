//go:build darwin || linux

package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"testing"
	"time"

	"otto/internal/access"
	"otto/internal/browser"
	"otto/internal/spa"
	"otto/internal/state"
	"otto/internal/workspaces"
)

func TestMountedBrowserSavedAddressFallsBackAfterLatePlannerReply(t *testing.T) {
	const (
		target     = "https://saved-browser-fixture.invalid/address"
		inputTitle = " Saved    address title "
		wantTitle  = "Saved address title"
		staleReply = `{"version":1,"output":{"title":"Late worker title","fetch_reader_title":false}}` + "\n"
		wantFrame  = `{"version":1,"input":{"operation":"plan_tab_patch","tab_patch":{"mode":"live","current_title":"","navigate":true,"title":" Saved    address title "}}}` + "\n"
	)
	if browserPlannerBudget != 200*time.Millisecond {
		t.Fatal("ordinary Browser planner deadline changed")
	}

	root := t.TempDir()
	fixtureBytes := []byte("attested fixture bytes; executor is injected")
	installBrowserPlannerFixture(t, root, "v0.9.6-rc.1", fixtureBytes)
	var attempts, lateReplies int
	f := integrated(t, func(_ *state.Store, o *BootOptions) {
		o.Environment = append(o.Environment, envFirstPartyPluginDir+"="+root)
		o.browserWorkerExec = func(ctx context.Context, _ string, worker spa.VerifiedFirstPartyWorker, frame []byte) ([]byte, error) {
			attempts++
			if worker.SHA256 != sha256HexBytes(fixtureBytes) || string(frame) != wantFrame {
				t.Fatal("ordinary saved Address selected unexpected worker bytes or facts")
			}
			if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > browserPlannerBudget {
				t.Fatal("ordinary saved Address lost the worker deadline")
			}
			<-ctx.Done()
			if ctx.Err() != context.DeadlineExceeded {
				t.Fatal("fixture lost the child deadline before returning its late reply")
			}
			lateReplies++
			return []byte(staleReply), nil
		}
	})

	ctx := context.Background()
	owner, ownerToken := seedAccount(t, f, "browser-address-owner", true)
	viewer, viewerToken := seedAccount(t, f, "browser-address-viewer", false)
	repo := workspaces.New(f.store)
	ws, err := repo.Create(ctx, "Browser deadline fixture", t.TempDir(), owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.SetMember(ctx, ws.ID, viewer.ID, workspaces.Viewer); err != nil {
		t.Fatal(err)
	}
	grants := access.NewGrantsRepo(f.store)
	if err := grants.SetGrants(ctx, viewer.ID, []access.Grant{{Feature: access.Browser, Capability: access.View}}); err != nil {
		t.Fatal(err)
	}

	list := "/api/v1/workspaces/" + ws.ID + "/browser/tabs"
	created := call(t, f.app.handler, http.MethodPost, list, `{"url":"about:blank"}`, ownerToken, nil)
	status(t, created, http.StatusOK)
	var tab browser.Tab
	if err := json.Unmarshal(created.Body.Bytes(), &tab); err != nil || tab.ID == "" || tab.Mode != "reader" {
		t.Fatal("ordinary creation did not save a Reader tab")
	}
	route := "/api/v1/browser/tabs/" + tab.ID
	status(t, call(t, f.app.handler, http.MethodPatch, route, `{"mode":"live"}`, ownerToken, nil), http.StatusOK)
	wire, err := json.Marshal(map[string]string{"url": target, "title": inputTitle})
	if err != nil {
		t.Fatal(err)
	}
	status(t, call(t, f.app.handler, http.MethodPatch, route, string(wire), viewerToken, nil), http.StatusForbidden)
	if attempts != 0 {
		t.Fatal("setup or denied Viewer dispatched a worker")
	}

	response := call(t, f.app.handler, http.MethodPatch, route, string(wire), ownerToken, nil)
	status(t, response, http.StatusOK)
	if attempts != 1 || lateReplies != 1 {
		t.Fatalf("Address patch attempts=%d late replies=%d, want 1 and 1", attempts, lateReplies)
	}
	var updated browser.Tab
	if err := json.Unmarshal(response.Body.Bytes(), &updated); err != nil ||
		updated.ID != tab.ID || updated.WorkspaceID != ws.ID || updated.Mode != "live" ||
		updated.URL != target || updated.Title != wantTitle {
		t.Fatal("late worker reply replaced ordinary same-ID native persistence")
	}

	f.app.Close()
	reopened, err := newApplication(ctx, f.store, f.options)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	response = call(t, reopened.handler, http.MethodGet, list, "", ownerToken, nil)
	status(t, response, http.StatusOK)
	var saved []browser.Tab
	if err := json.Unmarshal(response.Body.Bytes(), &saved); err != nil || !reflect.DeepEqual(saved, []browser.Tab{updated}) {
		t.Fatal("reopened application did not return the exact saved tab")
	}
	if attempts != 1 {
		t.Fatal("saved tab readback replayed the planner")
	}
}
