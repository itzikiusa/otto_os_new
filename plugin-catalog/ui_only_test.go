package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestHomeUIOnlyReleaseHasNoWorkerAndRetainsPriorSelection(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the offline gh fixture uses a POSIX shell")
	}
	ctx := t.Context()
	root, donor, tools := t.TempDir(), t.TempDir(), t.TempDir()
	const stable = "v1.2.3"
	const rc = "v1.3.0-rc.1"
	stableCommit := strings.Repeat("a", 40)
	rcCommit := strings.Repeat("b", 40)
	archive := filepath.Join(donor, uiAssetName("home"))

	ui := filepath.Join(donor, "ui")
	if err := os.Mkdir(ui, 0700); err != nil {
		t.Fatal(err)
	}
	const page = "export default function Home() {}\n"
	const inbox = "export default function Inbox() {}\n"
	writeSourceFixture(t, filepath.Join(ui, "home.mjs"), page)
	writeSourceFixture(t, filepath.Join(ui, "home-needs-you-link.mjs"), inbox)
	writeSourceFixture(t, filepath.Join(ui, "manifest.json"), fmt.Sprintf(`{
		"schema":1, "plugin":"home",
		"routes":{"home":{"file":"home.mjs","export":"default"}},
		"embeds":{"homeNeedsYouLink":{"file":"home-needs-you-link.mjs","export":"default"}},
		"styles":[], "assets":{"home.mjs":%q,"home-needs-you-link.mjs":%q}
	}`, fixtureDigest(page), fixtureDigest(inbox)))
	if err := run(ctx, []string{"pack-ui", "--ui", ui, "--out", donor, "home"}, io.Discard); err != nil {
		t.Fatal(err)
	}
	payload, err := os.ReadFile(archive)
	if err != nil {
		t.Fatal(err)
	}
	publishFixture := func(tag, commit, archived string) {
		t.Helper()
		t.Setenv("OTTO_HOME_UI_FIXTURE_COMMIT", commit)
		row := fmt.Sprintf(`[[{"tag_name":%q,"prerelease":%t,"published_at":"2026-12-01T00:00:00Z","assets":[%s]}]]`,
			tag, strings.Contains(tag, "-rc."), asset(uiAssetName("home"), archived))
		writeSourceFixture(t, filepath.Join(donor, "releases.json"), row)
	}
	t.Setenv("PATH", tools)
	t.Setenv("OTTO_HOME_UI_FIXTURE_DIR", donor)
	for name, script := range map[string]string{
		"go": "#!/bin/sh\n: > \"$OTTO_HOME_UI_FIXTURE_DIR/go-called\"\nexit 90\n",
		"gh": `#!/bin/sh
set -eu
case "$1:$4" in
  api:--paginate) exec /bin/cat "$OTTO_HOME_UI_FIXTURE_DIR/releases.json" ;;
  api:repos/itzikiusa/otto-plugin-home/commits/*)
    printf '{"sha":"%s"}' "$OTTO_HOME_UI_FIXTURE_COMMIT" ;;
  api:repos/itzikiusa/otto-plugin-home/git/ref/tags/*)
    commit="$OTTO_HOME_UI_FIXTURE_COMMIT"
    if test -f "$OTTO_HOME_UI_FIXTURE_DIR/tag-moved"; then
      commit=cccccccccccccccccccccccccccccccccccccccc
    fi
    printf '{"ref":"refs/tags/%s","object":{"type":"commit","sha":"%s"}}' "${4##*/}" "$commit" ;;
  release:--repo)
    printf 'ui\n' >> "$OTTO_HOME_UI_FIXTURE_DIR/downloads"
    if test -f "$OTTO_HOME_UI_FIXTURE_DIR/move-during-download"; then
      : > "$OTTO_HOME_UI_FIXTURE_DIR/tag-moved"
    fi
    exec /bin/cat "$OTTO_HOME_UI_FIXTURE_DIR/$7" ;;
  *) : > "$OTTO_HOME_UI_FIXTURE_DIR/unexpected-gh"; exit 91 ;;
esac
`,
	} {
		if err := os.WriteFile(filepath.Join(tools, name), []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
	}

	install := func(ctx context.Context, tag string) error {
		return run(ctx, []string{"install", "--root", root, "--tag", tag, "home"}, io.Discard)
	}
	publishFixture(stable, stableCommit, string(payload))
	if err := install(ctx, stable); err != nil {
		t.Fatal(err)
	}
	active := filepath.Join(root, "home", "active.json")
	stableMarker, err := os.ReadFile(active)
	if err != nil {
		t.Fatal(err)
	}
	selected := uiOnlySelection{
		Kind: uiOnlyKind, Version: localBuildVersion(stable, stableCommit),
		Source: uiOnlySource{Tag: stable, Commit: stableCommit, UISHA256: fixtureDigest(string(payload))},
	}
	got, err := decodeUIOnlyJSON[uiOnlySelection](stableMarker)
	if err != nil || got.Kind != selected.Kind || got.Version != selected.Version || got.Source != selected.Source {
		t.Fatalf("invalid activation: %s (%v)", stableMarker, err)
	}
	stableDir := filepath.Join(root, "home", "versions", got.Version)
	assertPayload(t, filepath.Join(stableDir, "ui/home.mjs"), page)
	assertPayload(t, filepath.Join(stableDir, packageReceipt), string(stableMarker))
	entries, err := os.ReadDir(stableDir)
	if err != nil || len(entries) != 3 {
		t.Fatalf("UI-only directory must hold only UI and its two metadata files: %v %v", entries, err)
	}
	if err := install(ctx, stable); err != nil {
		t.Fatal(err)
	}
	assertPayload(t, filepath.Join(donor, "downloads"), "ui\n")

	publishFixture(rc, rcCommit, "does not match the published archive")
	if err := install(ctx, rc); err == nil || !strings.Contains(err.Error(), "SHA-256") {
		t.Fatalf("wrong archive was accepted: %v", err)
	}
	assertPayload(t, active, string(stableMarker))

	publishFixture(rc, rcCommit, string(payload))
	moveDuring := filepath.Join(donor, "move-during-download")
	writeSourceFixture(t, moveDuring, "move the tag during fetch")
	if err := install(ctx, rc); err == nil || !strings.Contains(err.Error(), "tag changed") {
		t.Fatalf("moved source tag activated: %v", err)
	}
	assertPayload(t, active, string(stableMarker))
	for _, residue := range []string{moveDuring, filepath.Join(donor, "tag-moved")} {
		if err := os.Remove(residue); err != nil {
			t.Fatal(err)
		}
	}
	if err := install(ctx, rc); err != nil {
		t.Fatal(err)
	}
	rcMarker, err := os.ReadFile(active)
	if err != nil {
		t.Fatal(err)
	}
	gotRC, err := decodeUIOnlyJSON[uiOnlySelection](rcMarker)
	if err != nil || gotRC.Version != localBuildVersion(rc, rcCommit) {
		t.Fatalf("RC did not activate: %s (%v)", rcMarker, err)
	}

	publishFixture(stable, stableCommit, string(payload))
	if err := install(ctx, stable); err != nil {
		t.Fatalf("rollback to retained Stable: %v", err)
	}
	assertPayload(t, active, string(stableMarker))

	rcDir := filepath.Join(root, "home", "versions", gotRC.Version)
	writeSourceFixture(t, filepath.Join(rcDir, "ui/home.mjs"), "modified")
	publishFixture(rc, rcCommit, string(payload))
	if err := install(ctx, rc); err == nil || !strings.Contains(err.Error(), "SHA-256") {
		t.Fatalf("corrupted cached RC was accepted: %v", err)
	}
	assertPayload(t, active, string(stableMarker))

	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if err := install(cancelled, stable); err == nil {
		t.Fatal("cancelled install succeeded")
	}
	assertPayload(t, active, string(stableMarker))

	for _, forbidden := range []string{"go-called", "unexpected-gh"} {
		if _, err := os.Stat(filepath.Join(donor, forbidden)); !os.IsNotExist(err) {
			t.Fatalf("unexpected process or command: %s (%v)", forbidden, err)
		}
	}
}

func TestUIOnlyRecordRejectsAnyExecutableField(t *testing.T) {
	raw, err := json.Marshal(map[string]string{"kind": uiOnlyKind, "asset": "unexpected"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := decodeUIOnlyJSON[uiOnlySelection](raw); err == nil {
		t.Fatal("accepted a mixed UI and worker activation")
	}
}

func TestHomeUIOnlyToolDeclaration(t *testing.T) {
	for _, tc := range []struct {
		metadata string
		valid    bool
	}{
		{"", true},
		{`, "tools": ["list_workspaces"]`, true},
		{`, "tools": ["list_workspaces", "list_workspaces"]`, false},
		{`, "tools": ["otto.list_workspaces"]`, false},
		{`, "tools": ["git_status"]`, false},
		{`, "tools": "list_workspaces"`, false},
	} {
		manifest := []byte(`{"routes":{"home":{"export":"default"}}, "embeds":{"homeNeedsYouLink":{"export":"default"}}` + tc.metadata + `}`)
		if err := verifyUIOnlyEntries(manifest, "home"); (err == nil) != tc.valid {
			t.Errorf("Home metadata %q: got %v, accepted=%t", tc.metadata, err, tc.valid)
		}
	}
}
