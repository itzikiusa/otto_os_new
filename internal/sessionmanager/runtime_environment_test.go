package sessionmanager

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/transcript"
)

func snapshotManager(t *testing.T, captured *RuntimeEnvironment, isolated bool) *Manager {
	t.Helper()
	base, repo, _, _ := fixture(t)
	return New(repo, base.events, base.providers, Options{
		Home: base.options.Home, DataDir: base.options.DataDir,
		Isolated: isolated, RuntimeEnvironment: captured,
	})
}

func TestRuntimeEnvironmentNilKeepsExistingAmbientBehavior(t *testing.T) {
	m := snapshotManager(t, nil, false)
	e2e := strings.TrimSpace(os.Getenv("OTTO_E2E"))
	if want := e2e == "1" || strings.EqualFold(e2e, "true"); m.options.Isolated != want {
		t.Fatalf("nil isolation changed: got %v want %v", m.options.Isolated, want)
	}
	if m.runtimeEnvironment != nil || m.options.RuntimeEnvironment != nil {
		t.Fatal("nil constructor acquired a runtime override")
	}
	if !reflect.DeepEqual(m.transcriptEnvironment(), transcript.RootsEnvFromProcess()) {
		t.Fatal("nil constructor changed the ambient transcript configuration")
	}
	calls := 0
	if got := runtimeE2E(nil, func() string { calls++; return " original " }); got != " original " || calls != 1 {
		t.Fatal("nil path did not preserve the original lookup value and timing", calls)
	}
}

func TestRuntimeEnvironmentSnapshotCopiesCallerFieldsAndTranscriptRoots(t *testing.T) {
	t.Parallel()
	c, x, codex := t.TempDir(), t.TempDir(), t.TempDir()
	initialCodex := codex
	captured := &RuntimeEnvironment{E2E: "0", TranscriptRoots: c + ":" + x, CodexHome: &codex}
	m := snapshotManager(t, captured, false)
	captured.E2E = "1"
	captured.TranscriptRoots = "/not-the-captured-root:/not-the-other-captured-root"
	codex = "/not-the-captured-codex-home"
	replacement := "/not-the-captured-pointer"
	captured.CodexHome = &replacement
	if m.options.Isolated || m.runtimeEnvironment == captured || m.options.RuntimeEnvironment != nil {
		t.Fatal("manager retained caller authority or ambient isolation")
	}
	row := sessionmodel.Session{Meta: json.RawMessage(`{}`)}
	roots := m.TranscriptRootsFor(row)
	if got := roots.ClaudeDirs(); len(got) != 1 || got[0] != c {
		t.Fatalf("captured Claude root changed: %#v", got)
	}
	if got := roots.CodexDirs(); len(got) != 1 || got[0] != x {
		t.Fatalf("captured Codex root changed: %#v", got)
	}
	value := m.transcriptEnvironment()
	if value.CodexHome == nil || *value.CodexHome != initialCodex {
		t.Fatal("CodexHome pointer was not deeply copied")
	}
	*value.CodexHome = "/mutated-return-value"
	if next := m.transcriptEnvironment(); next.CodexHome == nil || *next.CodexHome != initialCodex {
		t.Fatal("returned transcript value escaped the captured option")
	}
	if got := runtimeE2E(m.runtimeEnvironment, func() string { t.Fatal("explicit snapshot read the ambient environment"); return "true" }); got != "0" {
		t.Fatal("explicit false was replaced by ambient true", got)
	}
}

func TestRuntimeEnvironmentIsolationTruthTableAndExplicitProtection(t *testing.T) {
	t.Parallel()
	base, repo, _, _ := fixture(t)
	for _, tc := range []struct {
		raw  string
		want bool
	}{
		{"", false}, {"0", false}, {"false", false}, {"yes", false}, {"1", true}, {" true ", true}, {"TrUe", true},
	} {
		m := New(repo, base.events, base.providers, Options{Home: base.options.Home, DataDir: base.options.DataDir, RuntimeEnvironment: &RuntimeEnvironment{E2E: tc.raw}})
		if m.options.Isolated != tc.want || m.transcriptEnvironment().Isolated != tc.want {
			t.Fatalf("source truth rule changed for %q", tc.raw)
		}
	}
	protected := New(repo, base.events, base.providers, Options{Home: base.options.Home, DataDir: base.options.DataDir, Isolated: true, RuntimeEnvironment: &RuntimeEnvironment{E2E: "0"}})
	if !protected.options.Isolated {
		t.Fatal("snapshot weakened explicitly enabled isolation")
	}
}

func TestRuntimeEnvironmentCapturedIsolatedAndUnsetCodexRoots(t *testing.T) {
	t.Parallel()
	m := snapshotManager(t, &RuntimeEnvironment{E2E: "true"}, false)
	roots := m.TranscriptRootsFor(sessionmodel.Session{Meta: json.RawMessage(`{}`)})
	want := filepath.Join(m.options.DataDir, "e2e-transcripts", "claude")
	if got := roots.ClaudeDirs(); len(got) != 1 || got[0] != want {
		t.Fatalf("captured isolation left its private data directory: %#v", got)
	}
	empty := ""
	unconfigured := snapshotManager(t, &RuntimeEnvironment{E2E: "0", CodexHome: &empty}, false)
	env := unconfigured.transcriptEnvironment()
	if env.CodexHome != nil || env.DefaultCodexRoot(unconfigured.options.Home) != filepath.Join(unconfigured.options.Home, ".codex", "sessions") {
		t.Fatal("empty CODEX_HOME did not retain source unset semantics")
	}
}

func TestRuntimeEnvironmentCapturedCodexActivityFallback(t *testing.T) {
	t.Parallel()
	codex := t.TempDir()
	initial := codex
	captured := &RuntimeEnvironment{E2E: "0", CodexHome: &codex}
	m := snapshotManager(t, captured, false)
	id := "private-captured-codex"
	row, err := m.repo.Create(context.Background(), sessionsrepo.NewSession{
		WorkspaceID: "ws", Kind: sessionmodel.Agent, Provider: "codex", Title: "Private captured activity",
		CWD: t.TempDir(), ProviderSessionID: &id, CreatedBy: "owner", Meta: json.RawMessage(`{"account_id":"../invalid"}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	if roots := m.TranscriptRootsFor(row); len(roots.AllDirs()) != 0 {
		t.Fatal("test did not exercise the original empty-root fallback")
	}
	path := filepath.Join(initial, "sessions", "rollout-fixture-"+id+".jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	codex = t.TempDir()
	captured.E2E = "true"
	if got := m.ActivityArtifact(context.Background(), row.ID); got == nil || *got != path {
		t.Fatalf("activity fallback did not use the captured private Codex home: %v", got)
	}
}
