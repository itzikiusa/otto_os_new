package daemonpath

import (
	"reflect"
	"strings"
	"testing"
)

func TestGoIntrospectionCannotSelectOrDownloadAnotherToolchain(t *testing.T) {
	for _, selection := range []struct {
		name    string
		entries []string
	}{
		{"default-auto", nil}, {"explicit-auto", []string{"GOTOOLCHAIN=auto"}},
		{"explicit-version", []string{"GOTOOLCHAIN=go1.99.0+auto"}},
		{"duplicates", []string{"GOTOOLCHAIN=auto", "GOTOOLCHAIN=go1.99.0"}},
	} {
		t.Run(selection.name, func(t *testing.T) {
			base := append([]string{"HOME=/synthetic/owned-home", "PATH=/synthetic/bin", "GOPATH=/synthetic/configured-gopath", "GOENV=/synthetic/configured-goenv", "UNCHANGED=literal"}, selection.entries...)
			before := append([]string(nil), base...)
			calls := 0
			got := Augment(base, Options{IsDir: func(string) bool { return false }, Probe: func(program string, args, env []string) (string, bool) {
				calls++
				if program == "npm" {
					if !reflect.DeepEqual(env, before) {
						t.Error("Go-only introspection policy leaked into npm discovery")
					}
					return "", false
				}
				if program != "go" || !reflect.DeepEqual(args, []string{"env", "GOPATH"}) {
					t.Fatalf("unexpected discovery: %q %q", program, args)
				}
				count := 0
				for _, entry := range env {
					if strings.HasPrefix(entry, "GOTOOLCHAIN=") {
						count++
						if entry != "GOTOOLCHAIN=local" {
							t.Errorf("Go introspection may select/download another toolchain: %q", entry)
						}
					}
				}
				if count != 1 {
					t.Errorf("Go introspection must have exactly one local selection; got %d", count)
				}
				for _, key := range []string{"HOME", "PATH", "GOPATH", "GOENV", "UNCHANGED"} {
					if envValue(env, key) != envValue(before, key) {
						t.Errorf("configured %s changed in probe", key)
					}
				}
				return "/synthetic/configured-gopath\n", true
			}})
			if calls != 2 {
				t.Errorf("normal npm/Go discovery calls=%d", calls)
			}
			if !reflect.DeepEqual(base, before) || !reflect.DeepEqual(got, before) {
				t.Error("probe-only policy changed caller or effective runtime/build environment")
			}
		})
	}
}
