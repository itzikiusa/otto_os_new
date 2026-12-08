package libraryhttp

import "testing"

func TestSourceLibraryHeadUsesAdminFeatureRungButReadCredentialClassification(t *testing.T) {
	f := setup(t)
	f.as("reader")
	mustCode(t, call(f, "GET", "/api/v1/library/skills", "", ""), 200)
	w := call(f, "HEAD", "/api/v1/library/skills", "", "")
	mustCode(t, w, 403)
	if w.Body.Len() != 0 {
		t.Fatal(w.Body.String())
	}
	f.as("admin")
	mustCode(t, call(f, "HEAD", "/api/v1/library/skills", "", ""), 200)
	session := "source-agent"
	f.a.ManagedSessionID = &session
	f.readonly = true
	mustCode(t, call(f, "HEAD", "/api/v1/library/skills", "", ""), 200)
}
