package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestInstallVerifiedPackageAndReturnToPreviousBinary(t *testing.T) {
	root := t.TempDir()
	name := "otto-plugin-git-" + runtime.GOOS + "-" + runtime.GOARCH
	legacy := "legacy worker"
	setFakeGH(t, releasePage("v1.0.0", asset(name, legacy)))
	t.Setenv("FAKE_GH_EXPECT_TAG", "v1.0.0")
	t.Setenv("FAKE_GH_PAYLOAD", legacy)
	install(t, root, "stable")

	const candidate = "v1.1.0-rc.2"
	files := fixturePackageFiles(t, candidate, name, 1)
	archive := makeArchive(t, files, nil)
	rcRelease := fmt.Sprintf(`{"tag_name":%q,"prerelease":true,"published_at":"2026-12-01T00:00:00Z","assets":[%s,%s]}`,
		candidate, asset(name, legacy), asset(name+".tar.gz", archive))
	stableRelease := strings.TrimSuffix(strings.TrimPrefix(releasePage("v1.0.0", asset(name, legacy)), "[["), "]]")
	t.Setenv("FAKE_GH_RELEASES", fmt.Sprintf(`[[%s, %s]]`, rcRelease, stableRelease))
	t.Setenv("FAKE_GH_EXPECT_TAG", candidate)
	setArchivePayload(t, archive)
	install(t, root, "rc")

	activePath := filepath.Join(root, "git", "active.json")
	data, err := os.ReadFile(activePath)
	if err != nil {
		t.Fatal(err)
	}
	var active struct {
		Version string `json:"version"`
		Asset   string `json:"asset"`
		SHA256  string `json:"sha256"`
		Package struct {
			Manifest      string `json:"manifest"`
			SHA256        string `json:"sha256"`
			ArchiveSHA256 string `json:"archive_sha256"`
		} `json:"package"`
	}
	if err := json.Unmarshal(data, &active); err != nil {
		t.Fatal(err)
	}
	if active.Version != candidate || active.Asset != name || active.SHA256 != fixtureDigest(files[name]) ||
		active.Package.Manifest != "otto-plugin.json" || active.Package.SHA256 != fixtureDigest(files["otto-plugin.json"]) || active.Package.ArchiveSHA256 != fixtureDigest(archive) {
		t.Fatalf("unexpected activation: %s", data)
	}
	versions := filepath.Join(root, "git", "versions")
	for path, content := range files {
		assertPayload(t, filepath.Join(versions, candidate, filepath.FromSlash(path)), content)
	}
	assertPayload(t, filepath.Join(versions, "v1.0.0", name), legacy)

	t.Setenv("FAKE_GH_EXPECT_TAG", "do not download cached releases")
	install(t, root, "stable")
	assertActive(t, root, "v1.0.0", name, legacy)
	install(t, root, "rc")
	assertPayload(t, activePath, string(data))
}

func TestInvalidPackagePreservesActiveSelection(t *testing.T) {
	name := "otto-plugin-git-" + runtime.GOOS + "-" + runtime.GOARCH
	const version = "v1.1.0"
	for _, tc := range []struct {
		name   string
		change func(map[string]string) *tar.Header
		want   string
	}{
		{"mismatched UI asset", func(files map[string]string) *tar.Header { files["ui/chunks/page.mjs"] = "wrong"; return nil }, "SHA-256"},
		{"undeclared UI asset", func(files map[string]string) *tar.Header { files["ui/rogue.mjs"] = "rogue"; return nil }, "unlisted"},
		{"missing UI asset", func(files map[string]string) *tar.Header { delete(files, "ui/chunks/page.mjs"); return nil }, "page.mjs"},
		{"asset type that the host cannot serve", func(files map[string]string) *tar.Header {
			addDeclaredUIAsset(files, "index.html", "<!doctype html><title>Fixture</title>")
			return nil
		}, "unsupported UI asset type"},
		{"connector modes on another plugin", func(files map[string]string) *tar.Header {
			files["otto-plugin.json"] = strings.TrimSuffix(files["otto-plugin.json"], "}") + `,"connector_modes":[]}`
			return nil
		}, "only"},
		{"incompatible ABI", func(files map[string]string) *tar.Header {
			files["otto-plugin.json"] = strings.Replace(files["otto-plugin.json"], `"host_abi":1`, `"host_abi":2`, 1)
			return nil
		}, "incompatible"},
		{"traversal", func(files map[string]string) *tar.Header { files["ui/../../outside"] = "bad"; return nil }, "path"},
		{"symlink", func(map[string]string) *tar.Header {
			return &tar.Header{Name: "ui/link", Typeflag: tar.TypeSymlink, Linkname: "../outside"}
		}, "entry type"},
		{"duplicate file", func(map[string]string) *tar.Header {
			return &tar.Header{Name: "ui/chunks/page.mjs", Typeflag: tar.TypeReg}
		}, "duplicate"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			setFakeGH(t, releasePage("v1.0.0", asset(name, "legacy")))
			t.Setenv("FAKE_GH_EXPECT_TAG", "v1.0.0")
			t.Setenv("FAKE_GH_PAYLOAD", "legacy")
			install(t, root, "stable")
			files := fixturePackageFiles(t, version, name, 1)
			archive := makeArchive(t, files, tc.change(files))
			t.Setenv("FAKE_GH_RELEASES", releasePage(version, asset(name+".tar.gz", archive)))
			t.Setenv("FAKE_GH_EXPECT_TAG", version)
			setArchivePayload(t, archive)
			err := run(t.Context(), []string{"install", "--prebuilt-preview", "--root", root, "git"}, io.Discard)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want %q", err, tc.want)
			}
			assertActive(t, root, "v1.0.0", name, "legacy")
			entries, err := os.ReadDir(filepath.Join(root, "git", "versions"))
			if err != nil || len(entries) != 1 || entries[0].Name() != "v1.0.0" {
				t.Fatalf("versions = %v, %v", entries, err)
			}
		})
	}
}

func addDeclaredUIAsset(files map[string]string, name, content string) {
	files["ui/"+name] = content
	manifest := files["ui/manifest.json"]
	files["ui/manifest.json"] = strings.Replace(manifest, `"assets":{`,
		fmt.Sprintf(`"assets":{%q:%q,`, name, fixtureDigest(content)), 1)
	files["otto-plugin.json"] = strings.Replace(files["otto-plugin.json"], fixtureDigest(manifest), fixtureDigest(files["ui/manifest.json"]), 1)
}

func fixturePackageFiles(t *testing.T, version, name string, abi int) map[string]string {
	t.Helper()
	files := map[string]string{name: "packaged worker", "ui/chunks/page.mjs": "export const Page = {};"}
	files["ui/manifest.json"] = fmt.Sprintf(`{"schema":1,"plugin":"git","routes":{"git":{"file":"chunks/page.mjs","export":"Page","source":"page.svelte"}},"embeds":{},"styles":[],"hostModules":[],"source":{},"assets":{"chunks/page.mjs":%q}}`, fixtureDigest(files["ui/chunks/page.mjs"]))
	files["otto-plugin.json"] = fmt.Sprintf(`{"schema":1,"plugin":"git","version":%q,"os":%q,"arch":%q,"host_abi":%d,"worker_protocol":1,"executable":{"file":%q,"sha256":%q},"ui":{"manifest":"ui/manifest.json","sha256":%q},"tools":[]}`,
		version, runtime.GOOS, runtime.GOARCH, abi, name, fixtureDigest(files[name]), fixtureDigest(files["ui/manifest.json"]))
	return files
}

func makeArchive(t *testing.T, files map[string]string, extra *tar.Header) string {
	t.Helper()
	var archive bytes.Buffer
	gzipWriter := gzip.NewWriter(&archive)
	tarWriter := tar.NewWriter(gzipWriter)
	for name, content := range files {
		if err := tarWriter.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Size: int64(len(content)), Mode: 0600}); err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(tarWriter, content); err != nil {
			t.Fatal(err)
		}
	}
	if extra != nil {
		if err := tarWriter.WriteHeader(extra); err != nil {
			t.Fatal(err)
		}
	}
	if err := tarWriter.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gzipWriter.Close(); err != nil {
		t.Fatal(err)
	}
	return archive.String()
}

func setArchivePayload(t *testing.T, archive string) {
	t.Helper()
	file := filepath.Join(t.TempDir(), "test-package.tar.gz")
	if err := os.WriteFile(file, []byte(archive), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKE_GH_PAYLOAD_FILE", file)
}

func fixtureDigest(payload string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(payload)))
}
