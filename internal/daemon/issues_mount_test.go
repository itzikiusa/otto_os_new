package daemon

import "testing"

func TestApplicationMountsConcreteIssues(t *testing.T) {
	t.Parallel()
	f := integrated(t, nil)
	status(t, call(t, f.app.handler, "GET", "/api/v1/issue/accounts", "", "", nil), 401)
	_, token := seedAccount(t, f, "private-issues-mount-root", true)
	response := call(t, f.app.handler, "GET", "/api/v1/issue/accounts", "", token, nil)
	status(t, response, 200)
	if response.Body.String() != "[]" {
		t.Fatal("fresh private profile accounts", response.Body.String())
	}
}
