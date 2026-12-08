package main

import (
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

func TestInstallSelectsReleaseByChannelAndRetainsVersions(t *testing.T) {
	root := filepath.Join(t.TempDir(), "install")
	name := "otto-plugin-git-" + runtime.GOOS + "-" + runtime.GOARCH
	stable := "stable executable"
	rc := "candidate executable"
	setFakeGH(t, fmt.Sprintf(`[[
		{"tag_name":"v3.0.0","draft":true,"published_at":"2026-12-01T00:00:00Z","assets":[%s]},
		{"tag_name":"v2.0.0","published_at":"2026-12-01T00:00:00Z","assets":[{"name":"other-platform"}]},
		{"tag_name":"v1.9.0","published_at":"2026-12-01T00:00:00Z","assets":[%s]},
		{"tag_name":"v2.0.0-beta.11","prerelease":true,"published_at":"2026-12-01T00:00:00Z","assets":[%s]},
		{"tag_name":"v2.0.0-rc.9","prerelease":true,"published_at":"2026-12-01T00:00:00Z","assets":[%s]}
	], [
		{"tag_name":"v1.10.0","published_at":"2026-12-01T00:00:00Z","assets":[%s]},
		{"tag_name":"v2.0.0-rc.10","prerelease":true,"published_at":"2026-12-01T00:00:00Z","assets":[%s]},
		{"tag_name":"v2.1.0-rc.1","prerelease":true,"published_at":null,"assets":[%s]}
	]]`, asset(name, stable), asset(name, stable), asset(name, rc), asset(name, rc), asset(name, stable), asset(name, rc), asset(name, rc)))
	t.Setenv("FAKE_GH_EXPECT_TAG", "v1.10.0")
	t.Setenv("FAKE_GH_PAYLOAD", stable)
	install(t, root, "stable")
	assertActive(t, root, "v1.10.0", name, stable)

	t.Setenv("FAKE_GH_EXPECT_TAG", "v2.0.0-rc.10")
	t.Setenv("FAKE_GH_PAYLOAD", rc)
	install(t, root, "rc")
	assertActive(t, root, "v2.0.0-rc.10", name, rc)
	assertPayload(t, filepath.Join(root, "git", "versions", "v1.10.0", name), stable)

	t.Setenv("FAKE_GH_EXPECT_TAG", "never download an already verified version")
	install(t, root, "stable")
	assertActive(t, root, "v1.10.0", name, stable)
	assertPayload(t, filepath.Join(root, "git", "versions", "v2.0.0-rc.10", name), rc)
}

func TestInstallFailurePreservesSelection(t *testing.T) {
	name := "otto-plugin-git-" + runtime.GOOS + "-" + runtime.GOARCH
	stable := "stable executable"
	for _, tc := range []struct {
		name      string
		asset     string
		payload   string
		wantError string
	}{
		{"missing digest", fmt.Sprintf(`{"name":%q}`, name), "wrong", "SHA-256"},
		{"wrong digest", asset(name, "expected"), "wrong", "SHA-256"},
		{"no compatible asset", asset("other-platform", "wrong"), "wrong", "compatible"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			setFakeGH(t, releasePage("v1.0.0", asset(name, stable)))
			t.Setenv("FAKE_GH_EXPECT_TAG", "v1.0.0")
			t.Setenv("FAKE_GH_PAYLOAD", stable)
			install(t, root, "stable")
			t.Setenv("FAKE_GH_RELEASES", releasePage("v1.1.0", tc.asset))
			t.Setenv("FAKE_GH_EXPECT_TAG", "v1.1.0")
			t.Setenv("FAKE_GH_PAYLOAD", tc.payload)
			err := run(t.Context(), []string{"install", "--prebuilt-preview", "--root", root, "git"}, io.Discard)
			if err == nil || !strings.Contains(err.Error(), tc.wantError) {
				t.Fatalf("error = %v, want %q", err, tc.wantError)
			}
			assertActive(t, root, "v1.0.0", name, stable)
			entries, err := os.ReadDir(filepath.Join(root, "git", "versions"))
			if err != nil || len(entries) != 1 || entries[0].Name() != "v1.0.0" {
				t.Fatalf("versions = %v, %v", entries, err)
			}
		})
	}
}

func TestInstallRefusesCorruptActiveOrExistingVersion(t *testing.T) {
	name := "otto-plugin-git-" + runtime.GOOS + "-" + runtime.GOARCH
	root := t.TempDir()
	setFakeGH(t, releasePage("v1.0.0", asset(name, "original")))
	t.Setenv("FAKE_GH_EXPECT_TAG", "v1.0.0")
	t.Setenv("FAKE_GH_PAYLOAD", "original")
	install(t, root, "stable")

	t.Setenv("FAKE_GH_RELEASES", releasePage("v1.0.0", asset(name, "republished")))
	err := run(t.Context(), []string{"install", "--prebuilt-preview", "--root", root, "git"}, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "SHA-256") {
		t.Fatalf("replaced digest was accepted: %v", err)
	}
	assertActive(t, root, "v1.0.0", name, "original")
	assertPayload(t, filepath.Join(root, "git", "versions", "v1.0.0", name), "original")

	activePath := filepath.Join(root, "git", "active.json")
	badRecord := `{"version":"../other","asset":"other","sha256":"old"}`
	if err := os.WriteFile(activePath, []byte(badRecord), 0600); err != nil {
		t.Fatal(err)
	}
	err = run(t.Context(), []string{"install", "--prebuilt-preview", "--root", root, "git"}, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "active.json") {
		t.Fatalf("corrupt active record was accepted: %v", err)
	}
	assertPayload(t, activePath, badRecord)
}

func TestInstallRejectsUnknownRepositoryAndRelativeRoot(t *testing.T) {
	for _, args := range [][]string{
		{"install", "--prebuilt-preview", "--root", t.TempDir(), "owner/another-project"},
		{"install", "--prebuilt-preview", "--root", "relative", "git"},
	} {
		err := run(t.Context(), args, io.Discard)
		if err == nil || (!strings.Contains(err.Error(), "catalog") && !strings.Contains(err.Error(), "absolute")) {
			t.Fatalf("run(%q) = %v", args, err)
		}
	}
}

func setFakeGH(t *testing.T, releases string) {
	t.Helper()
	bin := t.TempDir()
	const script = `#!/bin/sh
set -eu
case "$1" in
  api)
    test "$*" = "api --hostname github.com --paginate --slurp repos/itzikiusa/otto-plugin-git/releases?per_page=100"
    printf '%s' "$FAKE_GH_RELEASES"
    ;;
  release)
    test "$#" -eq 9
    test "$2" = download
    test "$3" = "$FAKE_GH_EXPECT_TAG"
    test "$4" = --repo
    test "$5" = github.com/itzikiusa/otto-plugin-git
    test "$6" = --pattern
    case "$7" in otto-plugin-git-*-*) ;; *) exit 61 ;; esac
    test "$8" = --output
    if [ "$9" != "-" ]; then exec > "$9"; fi
    if [ -n "${FAKE_GH_PAYLOAD_FILE:-}" ]; then
      /bin/cat "$FAKE_GH_PAYLOAD_FILE"
    else
      printf '%s' "$FAKE_GH_PAYLOAD"
    fi
    ;;
  *) exit 62 ;;
esac
`
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FAKE_GH_RELEASES", releases)
}

func install(t *testing.T, root, channel string) {
	t.Helper()
	if err := run(t.Context(), []string{"install", "--prebuilt-preview", "--root", root, "--channel", channel, "git"}, io.Discard); err != nil {
		t.Fatal(err)
	}
}

func releasePage(tag, releaseAsset string) string {
	return fmt.Sprintf(`[[{"tag_name":%q,"published_at":"2026-12-01T00:00:00Z","assets":[%s]}]]`, tag, releaseAsset)
}

func asset(name, body string) string {
	return fmt.Sprintf(`{"name":%q,"digest":"sha256:%x"}`, name, sha256.Sum256([]byte(body)))
}

func assertActive(t *testing.T, root, version, name, body string) {
	t.Helper()
	got, err := os.ReadFile(filepath.Join(root, "git", "active.json"))
	if err != nil {
		t.Fatal(err)
	}
	var record map[string]string
	if err := json.Unmarshal(got, &record); err != nil {
		t.Fatal(err)
	}
	if len(record) != 3 || record["version"] != version || record["asset"] != name || record["sha256"] != fmt.Sprintf("%x", sha256.Sum256([]byte(body))) {
		t.Fatalf("incorrect active record: %s", got)
	}
	assertPayload(t, filepath.Join(root, "git", "versions", version, name), body)
}

func assertPayload(t *testing.T, path, want string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil || string(got) != want {
		t.Fatalf("%s contained %q, %v. Want %q", path, got, err, want)
	}
}
