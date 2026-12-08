package sessionshttp

import (
	"errors"
	"fmt"
	"net/http/httptest"
	"testing"

	"otto/internal/auth"
	"otto/internal/core"
)

func TestPolicyUnknownTemplateIsSourceDenyEvenForRoot(t *testing.T) {
	f := setup(t)
	p := f.handler.(*handler).o.Policy
	u := f.users["root"]
	a := auth.Context{RealUser: u, EffectiveUser: u}
	for _, method := range []string{"GET", "HEAD", "POST", "OPTIONS"} {
		r := httptest.NewRequest(method, "/api/v1/not-registered", nil)
		e := p.Authorize(r, a, "/api/v1/not-registered")
		var c core.Error
		if !errors.As(e, &c) || c.Kind != core.Forbidden || c.Detail != "route not permitted" {
			t.Fatalf("%s unknown template authorization=%v", method, e)
		}
	}
	if e := p.Authorize(httptest.NewRequest("GET", "/api/v1/sessions", nil), a, "/api/v1/sessions"); e != nil {
		t.Fatalf("known source template refused=%v", e)
	}
}
func TestBoundFeatureLookupUsesRawURIIDBeforePathExtraction(t *testing.T) {
	f := setup(t)
	s := f.shell(t, "other", "sleep 20")
	encoded := fmt.Sprintf("%%%02X%s", s.ID[0], s.ID[1:])
	path := "/api/v1/sessions/" + encoded
	expect(t, f.call(t, "other", "GET", "/api/v1/sessions/"+s.ID, ""), 200)
	// Source bound_session_feature receives the concrete URI before Path<Id>
	// extraction. Even an unbound row is loaded with the raw encoded spelling.
	expect(t, f.call(t, "other", "GET", path, ""), 404)
	expect(t, f.call(t, "other", "HEAD", path, ""), 404)
	expect(t, f.call(t, "other", "POST", path+"/input", `{"text":false}`), 404)
	// Source root bypasses this feature lookup; screen/wait are excluded from
	// the exact bound-feature route set and use normal decoded handler paths.
	expect(t, f.call(t, "root", "GET", path, ""), 200)
	expect(t, f.call(t, "root", "POST", path+"/input", `{"text":false}`), 422)
	expect(t, f.call(t, "other", "GET", path+"/screen", ""), 200)
	expect(t, f.call(t, "other", "GET", path+"/wait?status=running&timeout_secs=0", ""), 200)
}
