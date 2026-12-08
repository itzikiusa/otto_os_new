package daemon

import (
	"otto/internal/k8s"
	"otto/internal/state"
	"reflect"
	"testing"
)

func TestKubernetesPrivateAdaptersAreExplicitAndKeepFinalHome(t *testing.T) {
	opts := privateFixtureBootOptions(t)
	if opts.Kubernetes == nil || opts.Kubernetes.Executor == nil || opts.Kubernetes.Locator == nil || opts.Kubernetes.Environment == nil {
		t.Fatal("fixture falls through to installed Kubernetes discovery")
	}
	locator := opts.Kubernetes.Locator
	if locator.Path == nil || locator.Home == nil || locator.SystemBins == nil || len(locator.SystemBins) != 0 {
		t.Fatal("private tool search falls back", locator)
	}
	home, _ := opts.Home()
	if *locator.Home != home {
		t.Fatal("fixture HOME differs", *locator.Home, home)
	}
	finalHome := t.TempDir()
	f := integrated(t, func(_ *state.Store, o *BootOptions) { o.Home = func() (string, bool) { return finalHome, true } })
	if f.options.Kubernetes == nil || *f.options.Kubernetes.Locator.Home != finalHome {
		t.Fatal("configure HOME override lost")
	}
}
func TestKubernetesAdaptersCloneAndTypedNil(t *testing.T) {
	if (BootOptions{}).Kubernetes != nil {
		t.Fatal("production defaults overridden")
	}
	if reflect.TypeOf(KubernetesAdapters{}).NumField() != 3 {
		t.Fatal("adapter overrides non-OS authority")
	}
	if got, e := cloneKubernetesAdapters(nil); got != nil || e != nil {
		t.Fatal(got, e)
	}
	path, home := "", "/private-fixture"
	original := &KubernetesAdapters{Environment: []string{}, Locator: &k8s.ToolLocator{Path: &path, Home: &home, SystemBins: []string{}}}
	cloned, e := cloneKubernetesAdapters(original)
	if e != nil {
		t.Fatal(e)
	}
	if cloned.Environment == nil || cloned.Locator.SystemBins == nil || cloned.Locator.Path == nil || *cloned.Locator.Path != "" {
		t.Fatal("explicit empty adapter became source default")
	}
	original.Environment = []string{"PATH=changed"}
	home = "changed"
	path = "changed"
	original.Locator.SystemBins = []string{"changed"}
	if len(cloned.Environment) != 0 || *cloned.Locator.Home != "/private-fixture" || *cloned.Locator.Path != "" || len(cloned.Locator.SystemBins) != 0 {
		t.Fatal("cloned adapter aliases mutable input")
	}
	withValues := &KubernetesAdapters{Environment: []string{"HOME=private"}, Locator: &k8s.ToolLocator{SystemBins: []string{"/private-bin"}}}
	copied, e := cloneKubernetesAdapters(withValues)
	if e != nil {
		t.Fatal(e)
	}
	withValues.Environment[0] = "changed"
	withValues.Locator.SystemBins[0] = "changed"
	if copied.Environment[0] != "HOME=private" || copied.Locator.SystemBins[0] != "/private-bin" {
		t.Fatal("slice backing storage aliased")
	}
	var typedNil *refusedK8sExecutor
	if _, e = cloneKubernetesAdapters(&KubernetesAdapters{Executor: typedNil}); e == nil {
		t.Fatal("typed-nil executor accepted")
	}
}
