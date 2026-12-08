package browserlive

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func fixtureRuntimeCatalog() []Pin {
	return []Pin{{Build: Chrome, Platform: "mac-arm64", Version: "fixture", Exe: "bin/chrome", Size: 1, SHA256: strings.Repeat("a", 64)}, {Build: ChromeHeadlessShell, Platform: "mac-arm64", Version: "fixture", Exe: "bin/chrome", Size: 1, SHA256: strings.Repeat("b", 64)}}
}
func runtimeFixture(t *testing.T, change func(*RuntimeOptions)) *LiveRuntime {
	t.Helper()
	options := RuntimeOptions{DataDir: t.TempDir(), Settings: DefaultLiveSettings(), Hooks: NoopHooks{}, Catalog: fixtureRuntimeCatalog(), Platform: func() string { return "mac-arm64" }, LookupEnv: func(string) (string, bool) { return "", false }, SweepEvery: time.Hour}
	if change != nil {
		change(&options)
	}
	runtime := NewLiveRuntime(options)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if e := runtime.Shutdown(ctx); e != nil {
			t.Error(e)
		}
	})
	return runtime
}
func fixtureOpenParams() OpenParams {
	return OpenParams{TabID: "tab1", WorkspaceID: "w1", OwnerID: "u1", Profile: EphemeralProfile, Viewport: DefaultViewport()}
}
func TestRuntimeSourceRemoveIfSame(t *testing.T) {
	old := "crashed session"
	replacement := "new live session"
	sessions := map[string]*string{"tab": &old}
	snapshot := sessions["tab"]
	sessions["tab"] = &replacement
	if removeRuntimeIfSame(sessions, "tab", snapshot) != nil {
		t.Fatal("removed replacement")
	}
	if sessions["tab"] != &replacement {
		t.Fatal("wrong replacement")
	}
	if removeRuntimeIfSame(sessions, "tab", &replacement) != &replacement {
		t.Fatal("not removed")
	}
	if removeRuntimeIfSame(sessions, "tab", &replacement) != nil {
		t.Fatal("removed twice")
	}
}
func TestRuntimeSourceStatusBothBuilds(t *testing.T) {
	runtime := runtimeFixture(t, nil)
	status := runtime.Status()
	if len(status.Builds) != 2 {
		t.Fatal(status)
	}
	for _, build := range status.Builds {
		if build.Installed {
			t.Fatal(build)
		}
	}
	if status.Sessions != 0 || status.Processes != 0 || status.Settings != DefaultLiveSettings() {
		t.Fatal(status)
	}
}
func TestRuntimeSourceNoEngineAndBadProfile(t *testing.T) {
	runtime := runtimeFixture(t, func(o *RuntimeOptions) {
		o.StartProxy = func(context.Context) (*GuardProxy, error) {
			t.Error("started proxy before engine validation")
			return nil, errors.New("unexpected")
		}
	})
	_, _, e := runtime.Open(context.Background(), fixtureOpenParams())
	var live *LiveError
	if !errors.As(e, &live) || (live.Kind != LiveNotInstalled && live.Kind != LiveUnsupported) {
		t.Fatal(e)
	}
	p := fixtureOpenParams()
	p.Profile = "../escape"
	_, _, e = runtime.Open(context.Background(), p)
	if !errors.As(e, &live) || live.Kind != LiveInvalid {
		t.Fatal(e)
	}
}
func TestRuntimeSourceUnpinnedInstallDenied(t *testing.T) {
	runtime := runtimeFixture(t, func(o *RuntimeOptions) {
		for i := range o.Catalog {
			o.Catalog[i].SHA256 = ""
		}
	})
	for _, build := range []ChromeBuild{Chrome, ChromeHeadlessShell} {
		_, e := runtime.StartInstall(build)
		var live *LiveError
		if !errors.As(e, &live) || live.Kind != LiveInvalid {
			t.Fatal(build, e)
		}
	}
}
