package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func packFixture(t *testing.T, slug string) (worker, ui string) {
	t.Helper()
	worker, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ui = t.TempDir()
	const content = "export default {}\n"
	manifest := uiDescriptor{Schema: 1, Plugin: slug, Routes: map[string]uiEntry{slug: {File: "page.mjs", Export: "default"}}, Assets: map[string]string{"page.mjs": fixtureDigest(content)}}
	data, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"page.mjs": content, "manifest.json": string(data)} {
		if err := os.WriteFile(filepath.Join(ui, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return worker, ui
}

func TestPackIsDeterministicAndInstallsThroughCatalog(t *testing.T) {
	worker, ui := packFixture(t, "git")
	const version = "v1.2.3"
	archive := "otto-plugin-git-" + runtime.GOOS + "-" + runtime.GOARCH + ".tar.gz"
	var first []byte
	for _, destination := range []string{t.TempDir(), t.TempDir()} {
		args := []string{"pack", "--version", version, "--worker", worker, "--ui", ui, "--out", destination, "git"}
		var out bytes.Buffer
		if err := run(t.Context(), args, &out); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(filepath.Join(destination, archive))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out.String(), fixtureDigest(string(data))) {
			t.Fatalf("pack output missing archive digest: %q", out.String())
		}
		if first != nil && !bytes.Equal(data, first) {
			t.Fatal("archives differ for identical inputs")
		}
		first = data
		if err := run(t.Context(), args, io.Discard); err == nil {
			t.Fatal("pack overwrote an existing archive")
		}
	}

	setFakeGH(t, releasePage(version, asset(archive, string(first))))
	t.Setenv("FAKE_GH_EXPECT_TAG", version)
	setArchivePayload(t, string(first))
	root := t.TempDir()
	install(t, root, "stable")
	path := filepath.Join(root, "git", "versions", version, packageManifest)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var manifest packageDescriptor
	if err := json.Unmarshal(data, &manifest); err != nil || manifest.Plugin != "git" || manifest.Version != version || !slices.Equal(manifest.Tools, []string{"list_repos", "git_status"}) {
		t.Fatalf("installed descriptor: %+v (%v)", manifest, err)
	}
}

func TestPackRejectsTamperedUIAndNonGoExecutable(t *testing.T) {
	worker, ui := packFixture(t, "git")
	out := t.TempDir()
	if err := os.WriteFile(filepath.Join(ui, "page.mjs"), []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	args := []string{"pack", "--version", "v1.2.3-rc.1", "--worker", worker, "--ui", ui, "--out", out, "git"}
	if err := run(t.Context(), args, io.Discard); err == nil || !strings.Contains(err.Error(), "SHA-256 mismatch") {
		t.Fatalf("tampered artifact: %v", err)
	}
	worker, ui = packFixture(t, "git")
	badWorker := filepath.Join(t.TempDir(), "not-go")
	if err := os.WriteFile(badWorker, []byte("fake executable"), 0700); err != nil {
		t.Fatal(err)
	}
	args = []string{"pack", "--version", "v1.2.3", "--worker", badWorker, "--ui", ui, "--out", out, "git"}
	if err := run(t.Context(), args, io.Discard); err == nil || !strings.Contains(err.Error(), "Go executable") {
		t.Fatalf("invalid executable: %v", err)
	}
	if entries, err := os.ReadDir(out); err != nil || len(entries) != 0 {
		t.Fatalf("failed pack left an artifact: %v, %v", entries, err)
	}
}

func TestPackConnectorModesRequiresExplicitDeclaration(t *testing.T) {
	worker, ui := packFixture(t, "connectors")
	const version = "v1.2.3-rc.1"
	binary := "otto-plugin-connectors-" + runtime.GOOS + "-" + runtime.GOARCH
	archive := binary + ".tar.gz"
	for _, test := range []struct {
		name     string
		modeFlag []string
		want     string
	}{
		{"legacy", nil, ""},
		{"declared", []string{"--connector-modes", "sftp,redis,mongodb"}, `["mongodb","redis","sftp"]`},
	} {
		t.Run(test.name, func(t *testing.T) {
			out := t.TempDir()
			args := []string{"pack", "--version", version, "--worker", worker, "--ui", ui, "--out", out}
			args = append(append(args, test.modeFlag...), "connectors")
			if err := run(t.Context(), args, io.Discard); err != nil {
				t.Fatal(err)
			}
			archivePath := filepath.Join(out, archive)
			unpacked := t.TempDir()
			if err := unpackPackage(unpacked, archivePath, binary); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(archivePath)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := verifyPackage(unpacked, "connectors", version, binary, fixtureDigest(string(data))); err != nil {
				t.Fatal(err)
			}
			descriptor, err := os.ReadFile(filepath.Join(unpacked, packageManifest))
			if err != nil {
				t.Fatal(err)
			}
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(descriptor, &fields); err != nil {
				t.Fatal(err)
			}
			if got := string(fields["connector_modes"]); got != test.want {
				t.Fatalf("connector_modes = %q, want %q", got, test.want)
			}
		})
	}
}

func TestPackRejectsInvalidConnectorModes(t *testing.T) {
	for _, test := range []struct {
		slug, list, want string
	}{
		{"connectors", "", "connector mode"},
		{"connectors", "redis,", "connector mode"},
		{"connectors", "redis,redis", "duplicate"},
		{"connectors", "not-a-mode", "connector mode"},
		{"git", "redis", "only"},
	} {
		out := t.TempDir()
		args := []string{"pack", "--version", "v1.2.3", "--worker", "missing", "--ui", "missing", "--out", out, "--connector-modes", test.list, test.slug}
		if err := run(t.Context(), args, io.Discard); err == nil || !strings.Contains(err.Error(), test.want) {
			t.Errorf("%s %q error = %v, want %q", test.slug, test.list, err, test.want)
		}
	}
}
