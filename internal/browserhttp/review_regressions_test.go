package browserhttp

import (
	"encoding/json"
	"otto/internal/auth"
	"otto/internal/browser"
	"otto/internal/sqlast"
	"strings"
	"testing"
)

func TestReviewSourceDefaultedPositionalCredentialPatch(t *testing.T) {
	f := setup(t)
	w := call(f.h, "POST", "/api/v1/workspaces/w/browser/credentials", `{"domain":"a.com","username":"alice","password":"secret"}`)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var c browser.Credential
	if e := json.Unmarshal(w.Body.Bytes(), &c); e != nil {
		t.Fatal(e)
	}
	for _, body := range []string{`[]`, `[null]`, `[null,null]`, `[null,null,null]`, `[null,null,null,null]`} {
		w = call(f.h, "PATCH", "/api/v1/browser/credentials/"+c.ID, body)
		if w.Code != 200 {
			t.Errorf("source defaulted PatchCredentialReq accepts %s: HTTP%d %s", body, w.Code, w.Body.String())
		}
	}
}
func TestReviewSourceDefaultedPositionalAnnotation(t *testing.T) {
	f := setup(t)
	for _, body := range []string{`["u","p"]`, `["u","p","","",""]`, `["u","p","","","",null]`, `["u","p","","","",null,null]`} {
		w := call(f.h, "POST", "/api/v1/workspaces/w/browser/annotations", body)
		if w.Code != 200 {
			t.Errorf("source defaulted CreateAnnotationReq accepts %s: HTTP%d %s", body, w.Code, w.Body.String())
		}
	}
}
func TestReviewSecretCredentialClassPrecedesShareScope(t *testing.T) {
	f := setup(t)
	f.actor.Scope = &auth.SessionScope{SessionID: "s", Role: auth.Editor}
	w := call(f.h, "POST", "/api/v1/browser/credentials/missing/reveal", `{"confirm":true}`)
	if w.Code != 403 || !strings.Contains(w.Body.String(), "cannot reveal or mint credentials") {
		t.Fatalf("source feature_guard Secret gate precedes share scope, HTTP%d %s", w.Code, w.Body.String())
	}
	if f.secrets.reads != 0 {
		t.Fatal("secret read before gate")
	}
}
func TestReviewReaderConstructorRejectsTypedNilRequiredDeps(t *testing.T) {
	f := setup(t)
	var policy *testPolicy
	var ss *testSecrets
	var reader *browser.PlainReader
	var parser *sqlast.Client
	for _, tc := range []struct {
		name string
		set  func(*Options)
	}{{"policy", func(o *Options) { o.Policy = policy }}, {"secrets", func(o *Options) { o.Secrets = ss }}, {"reader", func(o *Options) { o.Reader = reader }}, {"parser", func(o *Options) { o.Parser = parser }}} {
		o := f.h.o
		tc.set(&o)
		if _, e := NewReaderRoutes(o); e == nil {
			t.Errorf("typednil required %s accepted", tc.name)
		}
	}
}
