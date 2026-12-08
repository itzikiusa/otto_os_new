package main

import (
	"archive/tar"
	"compress/gzip"
	"debug/buildinfo"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const (
	fixtureSourceRepo   = "itzikiusa/otto-plugin-api"
	fixtureSourceTag    = "v1.2.3"
	fixtureSourceCommit = "1234567890abcdef1234567890abcdef12345678"
)

func TestLocalGoBinaryPrefersNewestStableOnPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake Go executables use a POSIX shell")
	}
	variants := []string{"go100.1.2", "go100.1.4", "go100.2rc1"}
	dirs := make([]string, 0, len(variants))
	for _, reported := range variants {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "go"), []byte("#!/bin/sh\nprintf '%s\\n' "+reported+"\n"), 0700); err != nil {
			t.Fatal(err)
		}
		dirs = append(dirs, dir)
	}
	t.Setenv("PATH", strings.Join(dirs, string(os.PathListSeparator)))
	got, err := localGoBinary(t.Context(), t.TempDir(), nil)
	if err != nil || got != filepath.Join(dirs[1], "go") {
		t.Fatalf("wanted the latest stable executable in PATH, got %q, %v", got, err)
	}
}

func TestLocalGoBinaryFindsCachedStableToolchain(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake Go executables use a POSIX shell")
	}
	cache, path := t.TempDir(), t.TempDir()
	t.Setenv("PATH", path)
	bootstrap := "#!/bin/sh\ncase \"$2\" in\nGOVERSION) printf '%s\\n' go100.1.2;;\nGOMODCACHE) printf '%s\\n' \"$OTTO_TEST_GO_CACHE\";;\nesac\n"
	write := func(path, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0700); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(path, "go"), bootstrap)
	executable := func(tag, platform string) string {
		return filepath.Join(cache, "golang.org", "toolchain@v0.0.1-"+tag+"."+platform, "bin", "go")
	}
	platform := runtime.GOOS + "-" + runtime.GOARCH
	best := executable("go100.1.4", platform)
	write(best, "#!/bin/sh\nprintf '%s\\n' go100.1.4\n")
	write(executable("go100.1.6", platform), "#!/bin/sh\nprintf '%s\\n' go100.1.2\n")
	write(executable("go100.2rc1", platform), "#!/bin/sh\nprintf '%s\\n' go100.2rc1\n")
	write(executable("go100.2.1", "wrong-platform"), "#!/bin/sh\nprintf '%s\\n' go100.2.1\n")
	got, err := localGoBinary(t.Context(), t.TempDir(), []string{"OTTO_TEST_GO_CACHE=" + cache})
	if err != nil || got != best {
		t.Fatalf("wanted cached stable toolchain %q, got %q, %v", best, got, err)
	}
}

func fetchFixtureSource(t *testing.T, repo, tag, scratch string) (releaseSource, error) {
	t.Helper()
	ref, err := resolveReleaseSource(t.Context(), repo, tag)
	if err != nil {
		return releaseSource{}, err
	}
	return fetchResolvedSource(t.Context(), ref, scratch)
}

func TestFetchReleaseSourcePinsExactTag(t *testing.T) {
	for _, mode := range []string{"lightweight", "annotated", "mismatch", "moved", "bad-archive", "bad-archive-commit"} {
		t.Run(mode, func(t *testing.T) {
			toolDir, scratch := t.TempDir(), t.TempDir()
			setSourceGH(t, toolDir, mode)
			source, err := fetchFixtureSource(t, fixtureSourceRepo, fixtureSourceTag, scratch)
			if mode != "lightweight" && mode != "annotated" {
				if err == nil {
					t.Fatalf("accepted %s release source", mode)
				}
				entries, readErr := os.ReadDir(scratch)
				if readErr != nil || len(entries) != 0 {
					t.Fatalf("failed extraction left scratch entries %v, %v", entries, readErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			rel, err := filepath.Rel(scratch, source.Dir)
			if source.Commit != fixtureSourceCommit || err != nil || !filepath.IsLocal(rel) {
				t.Fatalf("unexpected source: %+v", source)
			}
			data, err := os.ReadFile(filepath.Join(source.Dir, "go.mod"))
			if err != nil || string(data) != "module github.com/"+fixtureSourceRepo+"\n\ngo 1.27\n" {
				t.Fatalf("unexpected extracted go.mod %q: %v", data, err)
			}
		})
	}
	// Invalid input is rejected before the CLI can make a request.
	t.Setenv("PATH", t.TempDir())
	for _, input := range [][2]string{{"another/otto-plugin-api", fixtureSourceTag}, {fixtureSourceRepo, "main"}, {"itzikiusa/otto-plugin-unknown", fixtureSourceTag}} {
		if _, err := fetchFixtureSource(t, input[0], input[1], t.TempDir()); err == nil || strings.Contains(err.Error(), "gh api failed") {
			t.Fatalf("did not reject untrusted repo or tag locally: %v", err)
		}
	}
}

func TestExtractSourceRejectsInvalidEntries(t *testing.T) {
	const top = "itzikiusa-otto-plugin-api-1234567/"
	for _, test := range []struct {
		name    string
		entries []tar.Header
	}{
		{"traversal", []tar.Header{{Name: top + "../outside"}}},
		{"absolute", []tar.Header{{Name: "/outside"}}},
		{"windows-path", []tar.Header{{Name: top + `good\outside`}}},
		{"symlink", []tar.Header{{Name: top + "link", Typeflag: tar.TypeSymlink, Linkname: "go.mod"}}},
		{"hardlink", []tar.Header{{Name: top + "link", Typeflag: tar.TypeLink, Linkname: top + "go.mod"}}},
		{"duplicate", []tar.Header{{Name: top + "file"}, {Name: top + "file"}}},
		{"case-alias", []tar.Header{{Name: top + "dir/a"}, {Name: top + "DIR/b"}}},
		{"duplicate-directory", []tar.Header{{Name: top + "dir/", Typeflag: tar.TypeDir}, {Name: top + "dir/", Typeflag: tar.TypeDir}}},
		{"extra-root", []tar.Header{{Name: top + "file"}, {Name: "other/file"}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			scratch := t.TempDir()
			bundle := filepath.Join(scratch, "archive.tar.gz")
			makeSourceArchive(t, bundle, test.entries, nil)
			target := filepath.Join(scratch, "checkout")
			if err := os.Mkdir(target, 0700); err != nil {
				t.Fatal(err)
			}
			if err := extractSource(t.Context(), bundle, target, fixtureSourceCommit, maxSourceExpandedBytes); err == nil {
				t.Fatal("accepted invalid source archive")
			}
		})
	}
}

func TestExtractSourceRejectsExpandedLimitAndTrailingPayload(t *testing.T) {
	for _, test := range []struct {
		name   string
		limit  int64
		bodies []string
	}{
		{"expanded size", 512, []string{"manifest"}},
		{"trailing payload", 1024 * 1024, []string{"manifest", "extra payload after tar EOF"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			scratch := t.TempDir()
			bundle := filepath.Join(scratch, "archive.tar.gz")
			makeSourceArchive(t, bundle, []tar.Header{{Name: "repo-1234567/source", Size: 8}}, test.bodies)
			target := filepath.Join(scratch, "checkout")
			if err := os.Mkdir(target, 0700); err != nil {
				t.Fatal(err)
			}
			if err := extractSource(t.Context(), bundle, target, fixtureSourceCommit, test.limit); err == nil {
				t.Fatal("accepted invalid archive")
			}
		})
	}
}

func TestBuildReleaseWorkerUsesNativeLocalGo(t *testing.T) {
	source := releaseSource{Dir: t.TempDir(), Commit: fixtureSourceCommit}
	pkgDir := filepath.Join(source.Dir, "cmd", "otto-plugin-api")
	if err := os.MkdirAll(pkgDir, 0700); err != nil {
		t.Fatal(err)
	}
	replacement := filepath.Join(source.Dir, "third_party", "fixture")
	if err := os.MkdirAll(replacement, 0700); err != nil {
		t.Fatal(err)
	}
	writeSourceFixture(t, filepath.Join(source.Dir, "go.mod"), "module github.com/"+fixtureSourceRepo+"\n\ngo 1.27\n\nrequire example.invalid/fixture v0.0.0\nreplace example.invalid/fixture => ./third_party/fixture\n")
	writeSourceFixture(t, filepath.Join(replacement, "go.mod"), "module example.invalid/fixture\n\ngo 1.27\n")
	writeSourceFixture(t, filepath.Join(replacement, "fixture.go"), "package fixture\nconst Value = \"from released source\"\n")
	writeSourceFixture(t, filepath.Join(pkgDir, "main.go"), `package main
import ("fmt"; "runtime"; "example.invalid/fixture")
func main() { fmt.Printf("%s/%s: %s", runtime.GOOS, runtime.GOARCH, fixture.Value) }`)
	t.Setenv("GOOS", "none")
	t.Setenv("GOARCH", "none")
	t.Setenv("GOFLAGS", "-nonexistent-flag")
	t.Setenv("GOENV", filepath.Join(t.TempDir(), "go-environment-missing"))
	t.Setenv("GOWORK", filepath.Join(t.TempDir(), "workfile-missing"))
	t.Setenv("GOTOOLCHAIN", "go0.0")
	t.Setenv("CGO_ENABLED", "1")
	asset, _ := assetNames("api")
	destination := filepath.Join(t.TempDir(), asset)
	if err := buildReleaseWorker(t.Context(), source, "api", destination); err != nil {
		t.Fatal(err)
	}
	output, err := exec.CommandContext(t.Context(), destination).CombinedOutput()
	if err != nil || string(output) != runtime.GOOS+"/"+runtime.GOARCH+": from released source" {
		t.Fatalf("unexpected native binary output %q %v", output, err)
	}
	info, err := buildinfo.ReadFile(destination)
	if err != nil {
		t.Fatal(err)
	}
	for _, setting := range info.Settings {
		if setting.Key == "CGO_ENABLED" && setting.Value == "0" {
			return
		}
	}
	t.Fatalf("worker did not disable CGO: %v", info.Settings)
}

func TestBuildReleaseWorkerRejectsOutsideReplacement(t *testing.T) {
	scratch := t.TempDir()
	source := releaseSource{Dir: filepath.Join(scratch, "release"), Commit: fixtureSourceCommit}
	pkgDir := filepath.Join(source.Dir, "cmd", "otto-plugin-api")
	if err := os.MkdirAll(pkgDir, 0700); err != nil {
		t.Fatal(err)
	}
	writeSourceFixture(t, filepath.Join(source.Dir, "go.mod"), "module github.com/"+fixtureSourceRepo+"\n\ngo 1.27\n\nreplace example.invalid/fixture => ../outside\n")
	writeSourceFixture(t, filepath.Join(pkgDir, "main.go"), "package main\nfunc main() {}\n")
	asset, _ := assetNames("api")
	destination := filepath.Join(scratch, asset)
	err := buildReleaseWorker(t.Context(), source, "api", destination)
	if err == nil || !strings.Contains(err.Error(), "replacement") {
		t.Fatalf("accepted outside replacement: %v", err)
	}
	if _, err := os.Lstat(destination); !os.IsNotExist(err) {
		t.Fatalf("failed build created destination: %v", err)
	}
}

func setSourceGH(t *testing.T, dir, mode string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("offline gh fixture uses a POSIX shell")
	}
	bundle := filepath.Join(dir, "fixture.tar.gz")
	mod := "module github.com/" + fixtureSourceRepo + "\n\ngo 1.27\n"
	entry := tar.Header{Name: "itzikiusa-otto-plugin-api-1234567/go.mod", Size: int64(len(mod))}
	if mode == "bad-archive" {
		entry.Name += "/../escape"
	}
	archiveCommit := fixtureSourceCommit
	if mode == "bad-archive-commit" {
		archiveCommit = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	}
	makeSourceArchive(t, bundle, []tar.Header{
		{Name: "pax_global_header", Typeflag: tar.TypeXGlobalHeader, PAXRecords: map[string]string{"comment": archiveCommit}},
		entry,
	}, []string{"", mod})
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("OTTO_TEST_SOURCE_MODE", mode)
	t.Setenv("OTTO_TEST_SOURCE_BUNDLE", bundle)
	t.Setenv("OTTO_TEST_SOURCE_COMMIT", fixtureSourceCommit)
	t.Setenv("OTTO_TEST_SOURCE_MARKER", filepath.Join(dir, "archive-requested"))
	script := `#!/bin/sh
test "$1:$2:$3" = "api:--hostname:github.com" || exit 3
case "$4" in
  repos/itzikiusa/otto-plugin-api/commits/v1.2.3)
    printf '{"sha":"%s"}' "$OTTO_TEST_SOURCE_COMMIT"
    ;;
  repos/itzikiusa/otto-plugin-api/git/ref/tags/v1.2.3)
    sha=$OTTO_TEST_SOURCE_COMMIT
    type=commit
    case "$OTTO_TEST_SOURCE_MODE" in
      annotated) type=tag; sha=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa ;;
      mismatch) sha=bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb ;;
      moved) test ! -f "$OTTO_TEST_SOURCE_MARKER" || sha=bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb ;;
    esac
    printf '{"ref":"refs/tags/v1.2.3","object":{"type":"%s","sha":"%s"}}' "$type" "$sha"
    ;;
  repos/itzikiusa/otto-plugin-api/git/tags/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa)
    printf '{"sha":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","object":{"type":"commit","sha":"%s"}}' "$OTTO_TEST_SOURCE_COMMIT"
    ;;
  repos/itzikiusa/otto-plugin-api/tarball/"$OTTO_TEST_SOURCE_COMMIT")
    : > "$OTTO_TEST_SOURCE_MARKER"
    cat "$OTTO_TEST_SOURCE_BUNDLE"
    ;;
  *) exit 3 ;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
}

func makeSourceArchive(t *testing.T, filename string, entries []tar.Header, bodies []string) {
	t.Helper()
	file, err := os.Create(filename)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(file)
	tw := tar.NewWriter(gz)
	for i := range entries {
		if err := tw.WriteHeader(&entries[i]); err != nil {
			t.Fatal(err)
		}
		if i < len(bodies) {
			if _, err := tw.Write([]byte(bodies[i])); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if len(bodies) > len(entries) {
		if _, err := gz.Write([]byte(bodies[len(entries)])); err != nil {
			t.Fatal(err)
		}
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
}

func writeSourceFixture(t *testing.T, filename, content string) {
	t.Helper()
	if err := os.WriteFile(filename, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}
