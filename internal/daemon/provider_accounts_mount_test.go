package daemon

import "testing"

func TestIntegratedProviderAccountsActualMount(t *testing.T) {
	f := integrated(t, nil)
	_, token := seedAccount(t, f, "private-provider-account-mount", false)
	status(t, call(t, f.app.handler, "GET", "/api/v1/auth/provider-accounts", "", "", nil), 401)
	w := call(t, f.app.handler, "GET", "/api/v1/auth/provider-accounts", "", token, nil)
	status(t, w, 200)
	if w.Body.String() != "[]" {
		t.Fatal("source empty owner account list", w.Body.String())
	}
	status(t, call(t, f.app.handler, "POST", "/api/v1/auth/provider-accounts", `{"provider":"claude","label":"Private profile"}`, token, nil), 200)
}
