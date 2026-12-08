//go:build unix

package sessionmanager

import (
	"context"
	"os"
	"otto/internal/core"
	"otto/internal/sessionmodel"
	"path/filepath"
	"testing"
)

func TestDiscoveryChatWorkRootGrantIsExactOwnedRevocableAndNotPublic(t *testing.T) {
	m, _, _, ws := fixture(t)
	ctx := context.Background()
	workID, chatID := core.NewID(), core.NewID()
	binding := DiscoveryChatRootBinding{WorkspaceID: ws.ID, StoryID: "story", ChatID: chatID, WorkID: workID}
	cwd := filepath.Join(m.options.DataDir, "product", "discovery-chat", workID)
	if !m.DiscoveryChatDataDirMatches(m.options.DataDir) || m.DiscoveryChatDataDirMatches(t.TempDir()) {
		t.Fatal("captured data identity")
	}
	if e := m.RecordDiscoveryChatRoot(ctx, binding); e != nil {
		t.Fatal(e)
	}
	if _, e := os.Stat(cwd); !os.IsNotExist(e) {
		t.Fatal("receipt allocated workroot", e)
	}
	if e := os.MkdirAll(cwd, 0777); e != nil {
		t.Fatal(e)
	}
	if e := m.checkLaunchPolicies(ctx, sessionmodel.Agent, ws, cwd, nil); e == nil {
		t.Fatal("public root admitted")
	}
	granted, release, e := m.DiscoveryChatRootContext(ctx, binding, cwd)
	if e != nil {
		t.Fatal(e)
	}
	if e = m.checkLaunchPolicies(granted, sessionmodel.Agent, ws, cwd, nil); e != nil {
		t.Fatal(e)
	}
	if m.refinementRoot(granted, ws.ID, cwd) != cwd {
		t.Fatal("exact sandbox root missing")
	}
	if e = m.checkLaunchPolicies(granted, sessionmodel.Agent, ws, filepath.Dir(cwd), nil); e == nil {
		t.Fatal("grant admitted parent")
	}
	foreign := New(m.repo, m.events, m.providers, m.options)
	if e = foreign.checkLaunchPolicies(granted, sessionmodel.Agent, ws, cwd, nil); e == nil {
		t.Fatal("foreign manager admitted")
	}
	wrong := binding
	wrong.StoryID = "another-story"
	if _, _, e = m.DiscoveryChatRootContext(ctx, wrong, cwd); e == nil {
		t.Fatal("foreign story receipt admitted")
	}
	release()
	release()
	if e = m.checkLaunchPolicies(granted, sessionmodel.Agent, ws, cwd, nil); e == nil {
		t.Fatal("revoked grant admitted")
	}
	// Disk receipt survives a service/manager restart, but a new context is required.
	restarted := New(m.repo, m.events, m.providers, m.options)
	again, done, e := restarted.DiscoveryChatRootContext(ctx, binding, cwd)
	if e != nil {
		t.Fatal(e)
	}
	defer done()
	if e = restarted.checkLaunchPolicies(again, sessionmodel.Agent, ws, cwd, nil); e != nil {
		t.Fatal(e)
	}
	if e = os.Rename(cwd, cwd+"-old"); e != nil {
		t.Fatal(e)
	}
	if e = os.Mkdir(cwd, 0700); e != nil {
		t.Fatal(e)
	}
	if e = restarted.checkLaunchPolicies(again, sessionmodel.Agent, ws, cwd, nil); e == nil {
		t.Fatal("replaced inode admitted")
	}
	if _, _, e = restarted.DiscoveryChatRootContext(ctx, binding, cwd); e == nil {
		t.Fatal("receipt rebound to replacement")
	}
}
func TestDiscoveryChatWorkRootRejectsLinksUnmintedAndOtherPrivateRoots(t *testing.T) {
	m, _, _, ws := fixture(t)
	ctx := context.Background()
	workID := core.NewID()
	b := DiscoveryChatRootBinding{WorkspaceID: ws.ID, StoryID: "story", ChatID: core.NewID(), WorkID: workID}
	cwd := filepath.Join(m.options.DataDir, "product", "discovery-chat", workID)
	if e := os.MkdirAll(filepath.Dir(cwd), 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.Symlink(t.TempDir(), cwd); e != nil {
		t.Fatal(e)
	}
	if e := m.RecordDiscoveryChatRoot(ctx, b); e != nil {
		t.Fatal(e)
	}
	if _, _, e := m.DiscoveryChatRootContext(ctx, b, cwd); e == nil {
		t.Fatal("symlink root admitted")
	}
	if e := os.Remove(cwd); e != nil {
		t.Fatal(e)
	}
	if e := os.Mkdir(cwd, 0700); e != nil {
		t.Fatal(e)
	}
	unminted := b
	unminted.ChatID = core.NewID()
	if _, _, e := m.DiscoveryChatRootContext(ctx, unminted, cwd); e == nil {
		t.Fatal("unminted linked cwd admitted")
	}
	if _, _, e := m.DiscoveryChatRootContext(ctx, b, filepath.Join(m.options.DataDir, "sessions")); e == nil {
		t.Fatal("other private root admitted")
	}
	if e := os.Rename(filepath.Dir(cwd), filepath.Dir(cwd)+"-old"); e != nil {
		t.Fatal(e)
	}
	if e := os.Symlink(filepath.Dir(cwd)+"-old", filepath.Dir(cwd)); e != nil {
		t.Fatal(e)
	}
	if _, _, e := m.DiscoveryChatRootContext(ctx, b, cwd); e == nil {
		t.Fatal("symlink ancestor admitted")
	}
	b.WorkID = "../escape"
	if e := m.RecordDiscoveryChatRoot(ctx, b); e == nil {
		t.Fatal("invalid generated ID admitted")
	}
}

func TestDiscoveryChatWorkRootReceiptPrivacyAndWorkspaceBinding(t *testing.T) {
	m, _, _, ws := fixture(t)
	ctx := context.Background()
	b := DiscoveryChatRootBinding{WorkspaceID: ws.ID, StoryID: "story", ChatID: core.NewID(), WorkID: core.NewID()}
	if e := m.RecordDiscoveryChatRoot(ctx, b); e != nil {
		t.Fatal(e)
	}
	receipt := filepath.Join(m.options.DataDir, "product", "discovery-authority", b.ChatID+".json")
	st, e := os.Stat(receipt)
	if e != nil || st.Mode().Perm() != 0600 {
		t.Fatal(st, e)
	}
	cwd := filepath.Join(m.options.DataDir, "product", "discovery-chat", b.WorkID)
	if e = os.MkdirAll(cwd, 0777); e != nil {
		t.Fatal(e)
	}
	granted, release, e := m.DiscoveryChatRootContext(ctx, b, cwd)
	if e != nil {
		t.Fatal(e)
	}
	defer release()
	wrongWS := ws
	wrongWS.ID = "other"
	if e = m.checkLaunchPolicies(granted, sessionmodel.Agent, wrongWS, cwd, nil); e == nil {
		t.Fatal("foreign workspace admitted")
	}
	if e = os.Chmod(receipt, 0644); e != nil {
		t.Fatal(e)
	}
	if e = m.checkLaunchPolicies(granted, sessionmodel.Agent, ws, cwd, nil); e == nil {
		t.Fatal("nonprivate receipt admitted")
	}
	if e = os.Chmod(receipt, 0600); e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(receipt, []byte(`{}`), 0600); e != nil {
		t.Fatal(e)
	}
	if _, _, e = m.DiscoveryChatRootContext(ctx, b, cwd); e == nil {
		t.Fatal("forged binding accepted")
	}
}

func TestDiscoveryChatAuthorityCannotCrossRefinementNamespace(t *testing.T) {
	m, _, _, ws := fixture(t)
	ctx := context.Background()
	id, work := core.NewID(), core.NewID()
	refine := RefinementRootBinding{WorkspaceID: ws.ID, StoryID: "story", ThreadID: id, WorkID: work}
	discovery := DiscoveryChatRootBinding{WorkspaceID: ws.ID, StoryID: "story", ChatID: id, WorkID: work}
	refineCWD := filepath.Join(m.options.DataDir, "product", "refine", work)
	discoveryCWD := filepath.Join(m.options.DataDir, "product", "discovery-chat", work)
	if e := m.RecordRefinementRoot(ctx, refine); e != nil {
		t.Fatal(e)
	}
	if e := m.PrepareRefinementRoot(ctx, refine, refineCWD); e != nil {
		t.Fatal(e)
	}
	if _, _, e := m.DiscoveryChatRootContext(ctx, discovery, discoveryCWD); e == nil {
		t.Fatal("refinement receipt adopted as discovery")
	}
	if e := m.RecordDiscoveryChatRoot(ctx, discovery); e != nil {
		t.Fatal(e)
	}
	if e := m.PrepareDiscoveryChatRoot(ctx, discovery, discoveryCWD); e != nil {
		t.Fatal(e)
	}
	granted, release, e := m.DiscoveryChatRootContext(ctx, discovery, discoveryCWD)
	if e != nil {
		t.Fatal(e)
	}
	defer release()
	if e = m.checkLaunchPolicies(granted, sessionmodel.Agent, ws, refineCWD, nil); e == nil {
		t.Fatal("discovery grant admitted refinement root")
	}
	if _, _, e = m.RefinementRootContext(ctx, refine, discoveryCWD); e == nil {
		t.Fatal("discovery cwd admitted as refinement")
	}
}
func TestDiscoveryChatPreparationRejectsSymlinkParentBeforeCreatingChild(t *testing.T) {
	m, _, _, ws := fixture(t)
	ctx := context.Background()
	b := DiscoveryChatRootBinding{WorkspaceID: ws.ID, StoryID: "story", ChatID: core.NewID(), WorkID: core.NewID()}
	if e := m.RecordDiscoveryChatRoot(ctx, b); e != nil {
		t.Fatal(e)
	}
	outside := t.TempDir()
	parent := filepath.Join(m.options.DataDir, "product", "discovery-chat")
	if e := os.Symlink(outside, parent); e != nil {
		t.Fatal(e)
	}
	cwd := filepath.Join(parent, b.WorkID)
	if e := m.PrepareDiscoveryChatRoot(ctx, b, cwd); e == nil {
		t.Fatal("symlink parent prepared")
	}
	if _, e := os.Stat(filepath.Join(outside, b.WorkID)); !os.IsNotExist(e) {
		t.Fatal("outside workroot created before validation", e)
	}
}
