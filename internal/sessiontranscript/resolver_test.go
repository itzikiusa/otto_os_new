package sessiontranscript_test

import (
	"context"
	"encoding/json"
	"os"
	"otto/internal/events"
	"otto/internal/identity"
	"otto/internal/meta"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/sessiontranscript"
	"otto/internal/state"
	"otto/internal/transcript"
	"otto/internal/workspaces"
	"path/filepath"
	"testing"
)

func ptr(s string) *string { return &s }
func TestSourceResolverPrecedenceAndFreshPathPersistence(t *testing.T) {
	ctx := context.Background()
	dir, home, cwd := t.TempDir(), t.TempDir(), t.TempDir()
	store, err := state.Open(ctx, filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	owner, err := identity.New(store).Create(ctx, "private-resolver", "unused-private-hash", "Private Resolver", true)
	if err != nil {
		t.Fatal(err)
	}
	workspace, err := workspaces.New(store).Create(ctx, "private resolver", cwd, owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	sessions := sessionsrepo.New(store)
	bus, _ := events.NewBus(16)
	defer bus.Close()
	manager := sessionmanager.New(sessions, bus, meta.NewRegistry(nil, meta.Host{LookupEnv: func(string) (string, bool) { return "", false }, ResolvesOnPath: func(string) bool { return false }}), sessionmanager.Options{Home: home, DataDir: dir, Isolated: true})
	claude, codex := filepath.Join(dir, "claude"), filepath.Join(dir, "codex")
	roots := transcript.RootsEnv{Explicit: claude + ":" + codex}
	native := filepath.Join(claude, transcript.EncodeCWD(cwd), "provider-session.jsonl")
	if err = os.MkdirAll(filepath.Dir(native), 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(native, []byte("{}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	row, err := sessions.Create(ctx, sessionsrepo.NewSession{WorkspaceID: workspace.ID, Kind: sessionmodel.Agent, Provider: "claude", Title: "private", CWD: cwd, CreatedBy: owner.ID, ProviderSessionID: ptr("provider-session")})
	if err != nil {
		t.Fatal(err)
	}
	resolver, err := sessiontranscript.New(sessiontranscript.Options{Manager: manager, Sessions: sessions, Roots: roots})
	if err != nil {
		t.Fatal(err)
	}
	resolved, why := resolver.Resolve(ctx, row)
	if why != nil || resolved.Provider != transcript.ProviderClaude || resolved.Path != native {
		t.Fatal("native locator", resolved, why)
	}
	persisted, err := sessions.TranscriptPath(ctx, row.ID)
	if err != nil || persisted == nil || *persisted != native {
		t.Fatal("fresh locator not recorded", err)
	}
	missing := filepath.Join(dir, "missing.jsonl")
	_, fresh, why := resolver.ResolveSync(row, &missing)
	if fresh || why == nil || *why != transcript.TranscriptMissing {
		t.Fatal("missing persisted path fell back", why)
	}
	outside := filepath.Join(t.TempDir(), "rollout-private.jsonl")
	if err = os.WriteFile(outside, []byte("{}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	row.Meta, _ = json.Marshal(map[string]string{"e2e_transcript_path": outside})
	isolated, err := sessiontranscript.New(sessiontranscript.Options{Manager: manager, Sessions: sessions, Roots: transcript.RootsEnv{Explicit: roots.Explicit, Isolated: true}})
	if err != nil {
		t.Fatal(err)
	}
	resolved, _, why = isolated.ResolveSync(row, &native)
	if why != nil || resolved.Path != outside || resolved.Provider != transcript.ProviderCodex {
		t.Fatal("isolated explicit path precedence", resolved, why)
	}
	row.Provider = "agy"
	_, _, why = isolated.ResolveSync(row, &native)
	if why == nil || *why != transcript.ProviderUnsupported {
		t.Fatal("unsupported provider bypassed", why)
	}
}
