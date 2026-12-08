package daemon

import (
	"net/http"
	"reflect"
	"testing"
)

func checkSavedThreadEdit(t *testing.T, router http.Handler, owner, admin, root, restricted string) {
	t.Helper()
	const path = "/api/v1/runtime-sessions/child"
	get := func(path string) map[string]any {
		t.Helper()
		w := call(t, router, http.MethodGet, path, "", owner, nil)
		status(t, w, http.StatusOK)
		return jsonBody(t, w)
	}
	patch := func(path, body, token string, want int) map[string]any {
		t.Helper()
		w := call(t, router, http.MethodPatch, path, body, token, nil)
		status(t, w, want)
		if want == http.StatusOK {
			return jsonBody(t, w)
		}
		return nil
	}
	before := get(path)
	parent := get("/api/v1/runtime-sessions/parent")
	patch(path, `{"title":"unauthorized"}`, owner, http.StatusForbidden)
	patch(path, `{"title":"unauthorized"}`, restricted, http.StatusForbidden)
	patch(path, `{"meta":{"notes":"unsupported"}}`, admin, http.StatusBadRequest)
	patch(path, `{"meta":{"account_id":"spoofed"}}`, admin, http.StatusBadRequest)
	patch(path, `{"meta":{"thread_pinned":"true"}}`, admin, http.StatusBadRequest)
	patch(path, `{"title":" \t "}`, admin, http.StatusBadRequest)
	patch("/api/v1/runtime-sessions/dormant", `{"title":"unowned runtime"}`, root, http.StatusNotFound)
	if got := get(path); !reflect.DeepEqual(got, before) {
		t.Fatalf("denied edits changed saved child: %#v", got)
	}
	after := patch(path, `{"title":"  New archived title  ","meta":{"thread_pinned":true,"thread_history":true,"thread_seen_at":"2025-12-01T00:00:00Z"}}`, admin, http.StatusOK)
	if after["title"] != "New archived title" || after["title_auto"] != nil {
		t.Fatalf("saved title edit = %#v", after)
	}
	for _, key := range []string{"id", "created_by", "workspace_id", "native_thread_id", "parent_id", "last_sequence", "status"} {
		if after[key] != before[key] {
			t.Fatalf("edit changed %s from %v to %v", key, before[key], after[key])
		}
	}
	if got := get(path); !reflect.DeepEqual(got, after) {
		t.Fatalf("successful reply differs from read back: %#v", got)
	}
	cleared := patch(path, `{"meta":{"thread_pinned":null}}`, admin, http.StatusOK)
	wantMeta := map[string]any{
		"personal_agent": "synthetic", "thread_history": true, "thread_seen_at": "2025-12-01T00:00:00Z",
	}
	if !reflect.DeepEqual(cleared["meta"], wantMeta) || !reflect.DeepEqual(get("/api/v1/runtime-sessions/parent"), parent) {
		t.Fatalf("saved meta or sibling altered: %#v", cleared)
	}
}
