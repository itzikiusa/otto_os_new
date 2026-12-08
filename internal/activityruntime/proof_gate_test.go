//go:build !otto_git_plugin_only

package activityruntime

import (
	"context"
	"os"
	"otto/internal/events"
	"otto/internal/gitservice"
	"otto/internal/proof"
	"otto/internal/sessionmodel"
	"otto/internal/state"
	"path/filepath"
	"testing"
)

func proofGateFixture(t *testing.T) (ProofGateOptions, *state.Store) {
	t.Helper()
	s, e := state.Open(context.Background(), filepath.Join(t.TempDir(), "otto.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { s.Close() })
	b, e := events.NewBus(32)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(b.Close)
	p, e := proof.New(proof.Options{Store: s, Events: b})
	if e != nil {
		t.Fatal(e)
	}
	return ProofGateOptions{Lifecycle: context.Background(), Store: s, Proof: p, GitStore: gitservice.NewStore(s), Events: b, Environment: []string{}}, s
}
func TestProofGateSourceSettingsAndDetectionWithoutExecution(t *testing.T) {
	for _, tc := range []struct {
		v    string
		want bool
	}{{"", false}, {"0", false}, {"false", false}, {"1", true}, {"true", true}, {"TRUE", true}, {" true", false}, {"yes", false}} {
		if got := proofAutoTestEnabled([]string{"OTTO_PROOF_AUTO_TEST=" + tc.v}); got != tc.want {
			t.Fatalf("captured env %q %v", tc.v, got)
		}
	}
	dir := t.TempDir()
	if detectSessionTestCommand(dir) != nil {
		t.Fatal("no declared project")
	}
	write := func(n, s string) {
		t.Helper()
		if e := os.WriteFile(filepath.Join(dir, n), []byte(s), 0600); e != nil {
			t.Fatal(e)
		}
	}
	write("package.json", `{"test":"not necessarily a script"}`)
	if p := detectSessionTestCommand(dir); p == nil || *p != "npm test" {
		t.Fatal("source literal substring", p)
	}
	write("go.mod", "")
	if p := detectSessionTestCommand(dir); p == nil || *p != "go test ./..." {
		t.Fatal("go precedence", p)
	}
	write("Cargo.toml", "")
	if p := detectSessionTestCommand(dir); p == nil || *p != "cargo test" {
		t.Fatal("Cargo precedence", p)
	}
	bad := t.TempDir()
	if e := os.WriteFile(filepath.Join(bad, "package.json"), []byte{'"', 't', 'e', 's', 't', '"', 0xff}, 0600); e != nil {
		t.Fatal(e)
	}
	if detectSessionTestCommand(bad) != nil {
		t.Fatal("source read_to_string rejects invalidUTF8")
	}
}
func TestProofGateSourceRepoSelectionNoFolderFence(t *testing.T) {
	repos := []gitservice.Repo{{ID: "short", Path: "/outside"}, {ID: "long", Path: "/outside/nested"}, {ID: "other", Path: "/outside-other"}, {ID: "tie-last", Path: "/outside/nested"}}
	if p := selectSessionRepo(repos, "/outside/nested/worktree"); p == nil || *p != "tie-last" {
		t.Fatal("source longestbytepath+lasttie", p)
	}
	if p := selectSessionRepo(repos, "/outside-other-file"); p != nil {
		t.Fatal("separator boundary", p)
	}
	if p := selectSessionRepo(repos, "/outside"); p == nil || *p != "short" {
		t.Fatal("exactpath", p)
	}
	if p := selectSessionRepo([]gitservice.Repo{{ID: "slash", Path: "/outside/"}}, "/outside/file"); p != nil {
		t.Fatal("no invented path cleaning", p)
	}
}
func TestProofGateSameOwnersCapturedEnvAndCancelledGateNoChild(t *testing.T) {
	o, s := proofGateFixture(t)
	o.Environment = []string{"OTTO_PROOF_AUTO_TEST=1"}
	g, e := NewProofGate(o)
	if e != nil {
		t.Fatal(e)
	}
	o.Environment[0] = "OTTO_PROOF_AUTO_TEST=0"
	if !proofAutoTestEnabled(g.environment) {
		t.Fatal("captured env alias")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	g.GateSession(ctx, sessionmodel.Session{ID: "cancelled", WorkspaceID: "private", CWD: t.TempDir()})
	var n int
	if e = s.Reader.QueryRow(`SELECT count(*) FROM proof_packs`).Scan(&n); e != nil || n != 0 {
		t.Fatalf("canceled gate wrote/ran: %d %v", n, e)
	}
	if e = g.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
	if e = g.QueueSession(sessionmodel.Session{}); e == nil {
		t.Fatal("closedgate admitted")
	}
	if e = s.Reader.Ping(); e != nil {
		t.Fatal("closedborrowedStore", e)
	}
	bad := o
	bad.Environment = nil
	if _, e = NewProofGate(bad); e == nil {
		t.Fatal("ambientenv allowed")
	}
	other, e := events.NewBus(8)
	if e != nil {
		t.Fatal(e)
	}
	defer other.Close()
	bad = o
	bad.Events = other
	if _, e = NewProofGate(bad); e == nil {
		t.Fatal("foreignbus allowed")
	}
}
