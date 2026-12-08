package daemon

import (
	"os"
	"otto/internal/state"
	"path/filepath"
	"testing"
)

func TestIntegratedLibraryProviderRootsCaptureExplicitEnvironment(t *testing.T) {
	home, a, b := t.TempDir(), t.TempDir(), t.TempDir()
	for _, v := range []struct{ root, name string }{{a, "captured"}, {b, "later"}} {
		p := filepath.Join(v.root, "skills", v.name)
		if e := os.MkdirAll(p, 0700); e != nil {
			t.Fatal(e)
		}
		if e := os.WriteFile(filepath.Join(p, "SKILL.md"), []byte("---\nname: "+v.name+"\ndescription: privatefixture\n---\nbody"), 0600); e != nil {
			t.Fatal(e)
		}
	}
	t.Setenv("CODEX_HOME", b)
	f := integrated(t, func(_ *state.Store, o *BootOptions) {
		o.Home = func() (string, bool) { return home, true }
		o.Environment = []string{"CODEX_HOME=" + a}
	})
	_, token := seedAccount(t, f, "library-captured-root", true)
	w := call(t, f.app.handler, "GET", "/api/v1/library/provider-skills/codex/captured", "", token, nil)
	if w.Code != 200 {
		t.Fatalf("capturedCODEX_HOMEignored status%d %s", w.Code, w.Body.String())
	}
	w = call(t, f.app.handler, "GET", "/api/v1/library/provider-skills/codex/later", "", token, nil)
	if w.Code != 404 {
		t.Fatalf("liveprocessCODEX_HOMEleaked status%d %s", w.Code, w.Body.String())
	}
}
