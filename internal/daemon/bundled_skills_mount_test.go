package daemon

import "testing"

func TestIntegratedBundledSkillsActualMount(t *testing.T) {
	f := integrated(t, nil)
	_, root := seedAccount(t, f, "bundled-mount-root", true)
	w := call(t, f.app.handler, "GET", "/api/v1/library/bundled", "", root, nil)
	status(t, w, 200)
	w = call(t, f.app.handler, "HEAD", "/api/v1/library/bundled/skills-reviewer", "", root, nil)
	status(t, w, 200)
	if w.Body.Len() != 0 {
		t.Fatal(w.Body.String())
	}
}
