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

func TestMockupWorkRootOnlyFreshGeneratedScratchCanMintAndGrant(t *testing.T) {
	m, _, _, ws := fixture(t)
	ctx := context.Background()
	id := core.NewID()
	b := MockupRootBinding{WorkspaceID: ws.ID, StoryID: "story", AttachmentID: id}
	cwd := filepath.Join(m.options.DataDir, "product", "mockup_assist", id)
	if !m.MockupDataDirMatches(m.options.DataDir) || m.MockupDataDirMatches(t.TempDir()) {
		t.Fatal("selected root identity")
	}
	if e := m.PrepareMockupRoot(ctx, b, cwd); e != nil {
		t.Fatal(e)
	}
	if e := m.checkLaunchPolicies(ctx, sessionmodel.Agent, ws, cwd, nil); e == nil {
		t.Fatal("prepare became public permission")
	}
	grant, release, e := m.MockupRootContext(ctx, b, cwd)
	if e != nil {
		t.Fatal(e)
	}
	if e = m.checkLaunchPolicies(grant, sessionmodel.Agent, ws, cwd, nil); e != nil {
		t.Fatal(e)
	}
	if e = m.checkLaunchPolicies(grant, sessionmodel.Agent, ws, filepath.Dir(cwd), nil); e == nil {
		t.Fatal("parent granted")
	}
	if m.refinementRoot(grant, "another-workspace", cwd) != "" {
		t.Fatal("foreign workspace granted")
	}
	foreign := New(m.repo, m.events, m.providers, m.options)
	if e = foreign.checkLaunchPolicies(grant, sessionmodel.Agent, ws, cwd, nil); e == nil {
		t.Fatal("foreign manager")
	}
	wrong := b
	wrong.StoryID = "other"
	if _, _, e = m.MockupRootContext(ctx, wrong, cwd); e == nil {
		t.Fatal("wrong story")
	}
	release()
	release()
	if e = m.checkLaunchPolicies(grant, sessionmodel.Agent, ws, cwd, nil); e == nil {
		t.Fatal("revoked grant")
	}
	if e = m.PrepareMockupRoot(ctx, b, cwd); e != nil {
		t.Fatal("owned persisted scratch cannot resume", e)
	}
}
func TestMockupWorkRootNeverAdoptsManualOrLinkedDirectory(t *testing.T) {
	for _, link := range []bool{false, true} {
		t.Run(map[bool]string{false: "manual", true: "symlink"}[link], func(t *testing.T) {
			m, _, _, ws := fixture(t)
			id := core.NewID()
			b := MockupRootBinding{WorkspaceID: ws.ID, StoryID: "story", AttachmentID: id}
			cwd := filepath.Join(m.options.DataDir, "product", "mockup_assist", id)
			if e := os.MkdirAll(filepath.Dir(cwd), 0700); e != nil {
				t.Fatal(e)
			}
			if link {
				if e := os.Symlink(t.TempDir(), cwd); e != nil {
					t.Fatal(e)
				}
			} else {
				if e := os.Mkdir(cwd, 0700); e != nil {
					t.Fatal(e)
				}
				if e := os.WriteFile(filepath.Join(cwd, "manual"), []byte("untouched"), 0600); e != nil {
					t.Fatal(e)
				}
			}
			if e := m.PrepareMockupRoot(context.Background(), b, cwd); e == nil {
				t.Fatal("unminted existing path adopted")
			}
			if _, _, e := m.MockupRootContext(context.Background(), b, cwd); e == nil {
				t.Fatal("unminted path authorized")
			}
			if !link {
				raw, e := os.ReadFile(filepath.Join(cwd, "manual"))
				if e != nil || string(raw) != "untouched" {
					t.Fatal(string(raw), e)
				}
			}
		})
	}
}
func TestMockupReceiptRetiresAfterJoinedCleanupAndRefusesInodeReplacement(t *testing.T) {
	m, _, _, ws := fixture(t)
	ctx := context.Background()
	id := core.NewID()
	b := MockupRootBinding{WorkspaceID: ws.ID, StoryID: "story", AttachmentID: id}
	cwd := filepath.Join(m.options.DataDir, "product", "mockup_assist", id)
	if e := m.PrepareMockupRoot(ctx, b, cwd); e != nil {
		t.Fatal(e)
	}
	grant, release, e := m.MockupRootContext(ctx, b, cwd)
	if e != nil {
		t.Fatal(e)
	}
	if e = os.RemoveAll(cwd); e != nil {
		t.Fatal(e)
	}
	release()
	if e = m.checkLaunchPolicies(grant, sessionmodel.Agent, ws, cwd, nil); e == nil {
		t.Fatal("removed generation still authorized")
	}
	if e = m.PrepareMockupRoot(ctx, b, cwd); e != nil {
		t.Fatal("owned cleanup prevented source retry", e)
	}
	if e = os.Rename(cwd, cwd+"-original"); e != nil {
		t.Fatal(e)
	}
	if e = os.Mkdir(cwd, 0700); e != nil {
		t.Fatal(e)
	}
	if _, _, e = m.MockupRootContext(ctx, b, cwd); e == nil {
		t.Fatal("replacement rebound")
	}
	if e = m.PrepareMockupRoot(ctx, b, cwd); e == nil {
		t.Fatal("replacement adopted during prepare")
	}
}
