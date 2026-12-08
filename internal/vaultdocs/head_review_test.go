package vaultdocs

import (
	"testing"
)

func TestIndependentDocsHEADRequiresSourceProductEdit(t *testing.T) {
	f := newDocsHTTPFixture(t)
	path := f.path(httpSourceBindings[4].Pattern, "")
	docsHTTPStatus(t, f.call("GET", path, "viewer", ""), 200)
	docsHTTPStatus(t, f.call("HEAD", path, "viewer", ""), 403)
	docsHTTPStatus(t, f.call("HEAD", path, "role-viewer", ""), 200)
	run := f.seed(t, "independent-head-run", "done", false)
	docsHTTPStatus(t, f.call("HEAD", f.path(httpSourceBindings[5].Pattern, run.ID), "viewer", ""), 403)
}
