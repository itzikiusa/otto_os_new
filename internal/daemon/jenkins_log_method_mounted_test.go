package daemon

import (
	"context"
	"net/http"
	"testing"

	"otto/internal/access"
)

func TestMountedJenkinsLogMethodContract(t *testing.T) {
	f := integrated(t, nil)
	editor, token := seedAccount(t, f, "fixture-jenkins-log-method-editor", false)
	if err := f.app.grants.SetGrants(context.Background(), editor.ID, []access.Grant{{Feature: access.Ci, Capability: access.Edit}}); err != nil {
		t.Fatal(err)
	}
	const controller = "/01M93TV93P8HM2QKG2Z3G8F0C3"
	for _, route := range []string{"/log", "/stage-log"} {
		t.Run(route[1:], func(t *testing.T) {
			path := jenkinsControllersRoute + controller + route + "?job=fixture"
			read := call(t, f.app.handler, http.MethodGet, path, "", token, nil)
			status(t, read, http.StatusBadRequest)
			requireJenkinsWire(t, read, "Failed to deserialize query string: missing field `number`")

			refused := call(t, f.app.handler, http.MethodPost, path, "", token, nil)
			status(t, refused, http.StatusMethodNotAllowed)
			if got := refused.Header().Get("Allow"); got != "GET,HEAD" || refused.Body.Len() != 0 {
				t.Fatalf("read-only Jenkins log returned Allow=%q body=%q", got, refused.Body.String())
			}
		})
	}
}
