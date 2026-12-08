package daemon

import "testing"

func TestIntegratedAWSInvalidUTF8PathRetainsAuthenticationAndExtraction(t *testing.T) {
	f := integratedAWS(t)
	_, token := seedAccount(t, f, "aws-path-review-root", true)
	for _, path := range []string{
		"/api/v1/aws/accounts/%FF",
		"/api/v1/aws/accounts/missing/eks/clusters/%FF",
	} {
		status(t, call(t, f.app.handler, "GET", path, "", "", nil), 401)
		status(t, call(t, f.app.handler, "GET", path, "", token, nil), 400)
		response := call(t, f.app.handler, "HEAD", path, "", token, nil)
		status(t, response, 400)
		if response.Body.Len() != 0 {
			t.Fatal("invalid captured UTF8 HEAD returned a body", response.Body.String())
		}
	}
}
