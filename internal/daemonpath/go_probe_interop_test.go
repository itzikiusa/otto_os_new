//go:build daemonpath_go_interop

package daemonpath

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// Explicit root-run gate: no skip/PATH fallback, network or downloaded fixture.
func TestActualGoGOPATHDiscoveryDoesNotNeedModuleToolchain(t *testing.T) {
	bin, expected := os.Getenv("OTTO_DAEMONPATH_INTEROP_GO"), os.Getenv("OTTO_DAEMONPATH_INTEROP_GO_SHA256")
	if !filepath.IsAbs(bin) || filepath.Base(bin) != "go" || len(expected) != 64 {
		t.Fatal("explicit canonical Go executable and SHA256 required")
	}
	canonical, err := filepath.EvalSymlinks(bin)
	if err != nil || canonical != bin {
		t.Fatal("selected Go executable must be canonical")
	}
	info, err := os.Stat(bin)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
		t.Fatal("selected Go executable is not regular executable")
	}
	f, err := os.Open(bin)
	if err != nil {
		t.Fatal(err)
	}
	h := sha256.New()
	_, readErr := io.CopyBuffer(h, f, make([]byte, 64*1024))
	closeErr := f.Close()
	if readErr != nil || closeErr != nil || hex.EncodeToString(h.Sum(nil)) != expected {
		t.Fatal("selected Go executable SHA256 differs")
	}
	owned := t.TempDir()
	home, gopath := filepath.Join(owned, "home"), filepath.Join(owned, "configured-gopath")
	for _, dir := range []string{home, filepath.Join(gopath, "bin")} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(owned, "go.mod"), []byte("module synthetic-discovery-only\n\ngo 1.999.0\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(owned)
	base := []string{"HOME=" + home, "PATH=" + filepath.Dir(bin), "GOPATH=" + gopath, "GOMODCACHE=" + filepath.Join(owned, "module-cache"), "GOCACHE=" + filepath.Join(owned, "build-cache"), "GOENV=off", "GOWORK=off", "GOTOOLCHAIN=auto", "GOPROXY=off", "GOSUMDB=off", "GOTELEMETRY=off"}
	before := append([]string(nil), base...)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	opts := processOptions(ctx)
	opts.IsDir = func(path string) bool { return path == filepath.Join(gopath, "bin") }
	real := opts.Probe
	called, succeeded := false, false
	var selectedEnv []string
	opts.Probe = func(program string, args, environment []string) (string, bool) {
		out, ok := real(program, args, environment)
		if program == "go" {
			called = true
			succeeded = ok
			selectedEnv = append([]string(nil), environment...)
			if ok && strings.TrimSpace(out) != gopath {
				t.Errorf("actual Go lost configured GOPATH: %q", out)
			}
		}
		return out, ok
	}
	got := Augment(base, opts)
	if !called || !succeeded {
		t.Error("actual GOPATH introspection required unrelated module toolchain despite network being disabled")
	}
	if envValue(selectedEnv, "GOTOOLCHAIN") != "local" {
		t.Error("actual Go subprocess did not receive local-only introspection policy")
	}
	if !reflect.DeepEqual(base, before) || envValue(got, "GOTOOLCHAIN") != "auto" {
		t.Error("actual probe mutated caller/runtime toolchain policy")
	}
	if envValue(got, "PATH") != filepath.Join(gopath, "bin")+":"+filepath.Dir(bin) {
		t.Error("configured GOPATH/bin was not discovered")
	}
	for _, path := range []string{filepath.Join(owned, "module-cache"), filepath.Join(home, "go", "pkg", "mod")} {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Errorf("Go discovery created/retained a module/toolchain cache: %s", path)
		}
	}
	t.Logf("selected actual Go SHA256=%s; synthetic module1.999.0; GOPROXY/GOSUMDB off; no toolchain download admitted", expected)
}
