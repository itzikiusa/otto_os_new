package daemon

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"otto/internal/filesystemhttp"
	"otto/internal/idedap"
)

func TestLocalDelveGoSourcePlanUsesOnlySelectedSDKAndPrivateOutput(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sdkRoot, project := filepath.Join(base, "sdk"), filepath.Join(base, "project")
	toolDir := filepath.Join(sdkRoot, "pkg", "tool", runtime.GOOS+"_"+runtime.GOARCH)
	for _, dir := range []string{filepath.Join(sdkRoot, "bin"), toolDir, filepath.Join(sdkRoot, "src", "fmt")} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	tool := filepath.Join(sdkRoot, "bin", "go")
	for _, name := range []string{tool, filepath.Join(toolDir, "compile"), filepath.Join(toolDir, "link")} {
		if err := os.WriteFile(name, []byte("fixture executable; never run"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	sdk := selectLocalDelveGoSDK(base, []string{"GOROOT=" + sdkRoot, "PATH=/unused", "GOFLAGS=-exec=wrong", "GOPROXY=https://wrong.invalid"})
	if sdk == nil || sdk.executable != tool {
		t.Fatalf("did not pin the boot SDK: %+v", sdk)
	}
	controller := &localDebugController{goSDK: sdk}
	grant := filesystemhttp.IDELocalDebugGrant{
		Root: project, CWD: project, Program: filepath.Join(project, "main.go"), GoSource: true, GoImports: []string{"fmt"},
	}
	if _, err := controller.planLocalDelveGoBuild(grant, filepath.Join(base, "untrusted")); err == nil {
		t.Fatal("accepted a request-selected executable")
	}
	plan, err := controller.planLocalDelveGoBuild(grant, sdkRoot)
	if err != nil {
		t.Fatal(err)
	}
	session := filepath.Join(base, "otto-dlv-fixture")
	cmd := plan.command(session)
	if cmd.Program != tool || cmd.Dir != project || !slices.Equal(cmd.Args, []string{
		"build", "-buildvcs=false", "-gcflags=all=-N -l", "-o", filepath.Join(session, idedap.DelveGoBuildFilename), grant.Program,
	}) {
		t.Fatalf("wrong compiler command: %+v", cmd)
	}
	env := plan.environment(session)
	for _, e := range []string{"GOTOOLCHAIN=local", "GOENV=off", "GO111MODULE=off", "GOWORK=off", "GOPROXY=off", "CGO_ENABLED=0"} {
		if !slices.Contains(env, e) {
			t.Fatalf("missing %q: %v", e, env)
		}
	}
	if slices.Contains(env, "GOFLAGS=-exec=wrong") || slices.Contains(env, "GOPROXY=https://wrong.invalid") {
		t.Fatalf("request flags reached compiler: %v", env)
	}
	compile := filepath.Join(toolDir, "compile")
	replacement := filepath.Join(toolDir, "replacement")
	if err := os.WriteFile(replacement, []byte("wrong"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(replacement, compile); err != nil {
		t.Fatal(err)
	}
	if err := sdk.recheck(); err == nil {
		t.Fatal("did not reject replaced compiler")
	}
}
