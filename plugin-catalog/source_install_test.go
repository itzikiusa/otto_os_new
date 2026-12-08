package main

import (
	"archive/tar"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestInstallBuildsFromPublishedTagOnThisMachine(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("offline gh fixture uses a POSIX shell")
	}
	root, donor, tool := t.TempDir(), t.TempDir(), t.TempDir()
	manifest := fixturePackageFiles(t, fixtureSourceTag, "unused", 1)[uiManifest]
	manifest = strings.Replace(manifest, `"plugin":"git"`, `"plugin":"api"`, 1)
	ui := filepath.Join(donor, "ui")
	if err := os.MkdirAll(filepath.Join(ui, "chunks"), 0700); err != nil {
		t.Fatal(err)
	}
	writeSourceFixture(t, filepath.Join(ui, "manifest.json"), manifest)
	writeSourceFixture(t, filepath.Join(ui, "chunks", "page.mjs"), "export const Page = {};")
	if err := run(t.Context(), []string{"pack-ui", "--ui", ui, "--out", donor, "api"}, io.Discard); err != nil {
		t.Fatal(err)
	}
	uiArchive := filepath.Join(donor, uiAssetName("api"))
	uiBytes, err := os.ReadFile(uiArchive)
	if err != nil {
		t.Fatal(err)
	}
	writeSourceFixture(t, filepath.Join(donor, "releases.json"), releasePage(fixtureSourceTag, asset(uiAssetName("api"), string(uiBytes))))
	sourceArchive := filepath.Join(donor, "source.tar.gz")
	const prefix = "itzikiusa-otto-plugin-api-1234567/"
	mod := "module github.com/" + fixtureSourceRepo + "\n\ngo 1.27\n"
	main := `package main
import "fmt"
func main() { fmt.Print("built from the published tag") }`
	writeArchive := func(main string) {
		makeSourceArchive(t, sourceArchive, []tar.Header{
			{Name: prefix + "go.mod", Size: int64(len(mod))},
			{Name: prefix + "cmd/otto-plugin-api/main.go", Size: int64(len(main))},
		}, []string{mod, main})
	}
	writeArchive(main)
	stub := fmt.Sprintf(`#!/bin/sh
set -eu
case "$1:$4" in
  api:--paginate) exec /bin/cat "$OTTO_SOURCE_FIXTURE/releases.json" ;;
  api:repos/%s/commits/*) printf '{"sha":"%%s"}' "$OTTO_SOURCE_FIXTURE_COMMIT" ;;
  api:repos/%s/git/ref/tags/*)
    commit="$OTTO_SOURCE_FIXTURE_COMMIT"
    if test -f "$OTTO_SOURCE_FIXTURE/moved-tag"; then
      commit=bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb
    fi
    printf '{"ref":"refs/tags/%%s","object":{"type":"commit","sha":"%%s"}}' "${4##*/}" "$commit"
    ;;
  api:repos/%s/tarball/*) printf 'source\n' >> "$OTTO_SOURCE_FIXTURE/downloads"; exec /bin/cat "$OTTO_SOURCE_FIXTURE/source.tar.gz" ;;
  release:--repo)
    if test "${OTTO_SOURCE_FIXTURE_MOVE_TAG:-0}" = 1; then
      : > "$OTTO_SOURCE_FIXTURE/moved-tag"
    fi
    exec /bin/cat "$OTTO_SOURCE_FIXTURE/$7"
    ;;
  *) exit 64 ;;
esac
`, fixtureSourceRepo, fixtureSourceRepo, fixtureSourceRepo)
	gh := filepath.Join(tool, "gh")
	if err := os.WriteFile(gh, []byte(stub), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", tool+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("OTTO_SOURCE_FIXTURE", donor)
	t.Setenv("OTTO_SOURCE_FIXTURE_COMMIT", fixtureSourceCommit)
	args := []string{"install", "--root", root, "--tag", fixtureSourceTag, "api"}
	if err := run(t.Context(), args, io.Discard); err != nil {
		t.Fatal(err)
	}
	activePath := filepath.Join(root, "api", "active.json")
	activated, err := os.ReadFile(activePath)
	if err != nil {
		t.Fatal(err)
	}
	var selected selection
	if err := json.Unmarshal(activated, &selected); err != nil {
		t.Fatal(err)
	}
	if !validSelectedVersion(selected) || selected.Source.Commit != fixtureSourceCommit || !selected.Source.Prepared || selected.Package == nil {
		t.Fatalf("invalid source activation: %s", activated)
	}
	versionDir := filepath.Join(root, "api", "versions", selected.Version)
	output, err := exec.CommandContext(t.Context(), filepath.Join(versionDir, selected.Asset)).CombinedOutput()
	if err != nil || string(output) != "built from the published tag" {
		t.Fatalf("locally built worker returned %q, %v", output, err)
	}
	if err := run(t.Context(), args, io.Discard); err != nil {
		t.Fatalf("reuse verified locally built package: %v", err)
	}
	assertPayload(t, activePath, string(activated))
	assertPayload(t, filepath.Join(donor, "downloads"), "source\n")

	t.Run("reuse matching legacy package", func(t *testing.T) {
		legacy, active := installLegacySourceFixture(t, versionDir, selected, packageMCPTools("api"))
		args := []string{"install", "--root", filepath.Dir(filepath.Dir(active)), "--tag", fixtureSourceTag, "api"}
		if err := run(t.Context(), args, io.Discard); err != nil {
			t.Fatal(err)
		}
		observed := readSourceSelectionFixture(t, active)
		if observed.Version != legacy.Version || observed.Source.PackageIdentitySHA256 != "" {
			t.Fatalf("matching legacy package was replaced: %+v", observed)
		}
		assertPayload(t, filepath.Join(donor, "downloads"), "source\n")
	})

	t.Run("refresh stale legacy declaration", func(t *testing.T) {
		legacy, active := installLegacySourceFixture(t, versionDir, selected, []string{})
		root := filepath.Dir(filepath.Dir(active))
		versions := filepath.Join(root, "api", "versions")
		previous := filepath.Join(versions, legacy.Version, packageManifest)
		previousBytes, err := os.ReadFile(previous)
		if err != nil {
			t.Fatal(err)
		}
		args := []string{"install", "--root", root, "--tag", fixtureSourceTag, "api"}
		if err := run(t.Context(), args, io.Discard); err != nil {
			t.Fatal(err)
		}
		current := readSourceSelectionFixture(t, active)
		body, err := os.ReadFile(filepath.Join(versions, current.Version, packageManifest))
		if err != nil {
			t.Fatal(err)
		}
		var manifest packageDescriptor
		if err := json.Unmarshal(body, &manifest); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(manifest.Tools, []string{"api_list", "api_get_request"}) || current.Version == legacy.Version {
			t.Fatalf("source reinstall retained stale tools %v at %s", manifest.Tools, current.Version)
		}
		if current.Source == nil || !sha256Pattern.MatchString(current.Source.PackageIdentitySHA256) ||
			current.Source.PackageIdentitySHA256 != selected.Source.PackageIdentitySHA256 || current.Version != selected.Version {
			t.Fatalf("updated package has invalid or nondeterministic source identity: %+v", current.Source)
		}
		assertPayload(t, previous, string(previousBytes))
		if err := verifySelection(versions, "api", current.Asset, legacy); err != nil {
			t.Fatalf("archived legacy selection lost rollback eligibility: %v", err)
		}
		if err := run(t.Context(), args, io.Discard); err != nil {
			t.Fatal(err)
		}
		assertPayload(t, filepath.Join(donor, "downloads"), "source\nsource\n")

		mismatched := current
		source := *current.Source
		// Keep the directory prefix intact so validation must check the full digest.
		suffix := "0"
		if strings.HasSuffix(source.PackageIdentitySHA256, suffix) {
			suffix = "1"
		}
		source.PackageIdentitySHA256 = source.PackageIdentitySHA256[:63] + suffix
		mismatched.Source = &source
		if !validSelectedVersion(mismatched) {
			t.Fatal("test must preserve the accepted version prefix")
		}
		if err := verifyVersion(filepath.Join(versions, current.Version), "api", mismatched); err == nil || !strings.Contains(err.Error(), "source package identity") {
			t.Fatalf("full source identity mismatch was accepted: %v", err)
		}
	})

	newTag := "v1.2.4"
	t.Setenv("OTTO_SOURCE_FIXTURE_COMMIT", strings.Repeat("a", 40))
	writeSourceFixture(t, filepath.Join(donor, "releases.json"), releasePage(newTag, asset(uiAssetName("api"), string(uiBytes))))
	writeArchive("package main\nfunc broken(")
	if err := run(t.Context(), []string{"install", "--root", root, "api"}, io.Discard); err == nil {
		t.Fatal("compiler failure activated a release")
	}
	assertPayload(t, activePath, string(activated))
	entries, err := os.ReadDir(filepath.Dir(versionDir))
	if err != nil || len(entries) != 1 || entries[0].Name() != selected.Version {
		t.Fatalf("failed build published or left staging data: %v (%v)", entries, err)
	}

	writeArchive(main)
	t.Setenv("OTTO_SOURCE_FIXTURE_MOVE_TAG", "1")
	err = run(t.Context(), []string{"install", "--root", root, "--tag", newTag, "api"}, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "release tag changed") {
		t.Fatalf("install after release tag changed: %v", err)
	}
	assertPayload(t, activePath, string(activated))
	entries, err = os.ReadDir(filepath.Dir(versionDir))
	if err != nil || len(entries) != 1 || entries[0].Name() != selected.Version {
		t.Fatalf("moved tag published or left staging data: %v (%v)", entries, err)
	}
}

func installLegacySourceFixture(t *testing.T, original string, selected selection, tools []string) (selection, string) {
	t.Helper()
	root := filepath.Join(t.TempDir(), "api")
	version := localBuildVersion(selected.Source.Tag, selected.Source.Commit)
	directory := filepath.Join(root, "versions", version)
	if err := os.MkdirAll(directory, 0700); err != nil {
		t.Fatal(err)
	}
	descriptor := descriptorForPack("api", version, selected.Asset)
	descriptor.Tools = tools
	files, err := stagePackInputs(t.Context(), directory, filepath.Join(original, selected.Asset), filepath.Join(original, "ui"), descriptor)
	if err != nil {
		t.Fatal(err)
	}
	digest, err := archiveDigest(t.Context(), directory, files, selected.Asset, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	legacy, err := verifyPackage(directory, "api", version, selected.Asset, digest)
	if err != nil {
		t.Fatal(err)
	}
	source := *selected.Source
	source.PackageIdentitySHA256 = ""
	legacy.Source = &source
	if err := os.Chmod(filepath.Join(directory, legacy.Asset), 0500); err != nil {
		t.Fatal(err)
	}
	active := filepath.Join(root, "active.json")
	for _, receipt := range []string{filepath.Join(directory, packageReceipt), active} {
		if err := writeSelection(receipt, legacy); err != nil {
			t.Fatal(err)
		}
	}
	return legacy, active
}

func readSourceSelectionFixture(t *testing.T, path string) selection {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var selected selection
	if err := json.Unmarshal(data, &selected); err != nil {
		t.Fatal(err)
	}
	return selected
}
