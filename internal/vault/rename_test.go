package vault

import (
	"context"
	"errors"
	"os"
	"otto/internal/secretpaths"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSourceRenameFolderRewritesRelativeAttachmentsAndKeepsStyle(t *testing.T) {
	eng, root := engineFixture(t)
	ctx := context.Background()
	v, e := eng.Register(ctx, "w", "Rename", &root, false)
	if e != nil {
		t.Fatal(e)
	}
	for path, body := range map[string]string{"old/a.md": "# A\n\n[Target](../stay.md)\n![[pic.png]]", "stay.md": "# Stay", "outside.md": "[[old/a|Alias]] [A](old/a.md#head)"} {
		if _, e = eng.WriteNote(ctx, "w", v.ID, path, body, nil); e != nil {
			t.Fatal(e)
		}
	}
	if _, e = eng.WriteTextFile(ctx, "w", v.ID, "old/pic.txt", "asset", nil); e != nil {
		t.Fatal(e)
	}
	result, e := eng.Rename(ctx, "w", v.ID, "old", "deep/new")
	if e != nil || len(result.LinksFailed) != 0 || result.LinksUpdated != 3 {
		t.Fatal(result, e)
	}
	body, e := os.ReadFile(filepath.Join(root, "deep/new/a.md"))
	if e != nil || !strings.Contains(string(body), "../../stay.md") {
		t.Fatal(string(body), e)
	}
	body, e = os.ReadFile(filepath.Join(root, "outside.md"))
	if e != nil || !strings.Contains(string(body), "[[deep/new/a|Alias]]") || !strings.Contains(string(body), "(deep/new/a.md#head)") {
		t.Fatal(string(body), e)
	}
	if _, e = os.Stat(filepath.Join(root, "deep/new/pic.txt")); e != nil {
		t.Fatal("attachment move", e)
	}
	if _, e = eng.store.NoteMeta(ctx, v.ID, "old/a.md"); e == nil {
		t.Fatal("stale original index")
	}
	if _, e = eng.store.NoteMeta(ctx, v.ID, "deep/new/a.md"); e != nil {
		t.Fatal("moved row missing", e)
	}
}
func TestSourceRenameFailureReportsSourceAndStillPublishesMove(t *testing.T) {
	eng, root := engineFixture(t)
	ctx := context.Background()
	v, e := eng.Register(ctx, "w", "Failures", &root, false)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = eng.WriteNote(ctx, "w", v.ID, "from.md", "# From", nil); e != nil {
		t.Fatal(e)
	}
	if _, e = eng.WriteNote(ctx, "w", v.ID, "private/ref.md", "[[from]]", nil); e != nil {
		t.Fatal(e)
	}
	// Register owns a background scan. All setup calls have returned and this
	// fixture disables watchers, so joining admitted work fences the policy swap.
	eng.tasks.Wait()
	eng.options.Policy = secretpaths.NewProtectedSet(secretpaths.Env{Home: eng.home(), DataDir: filepath.Join(root, "private")})
	result, e := eng.Rename(ctx, "w", v.ID, "from.md", "to.md")
	if e != nil || len(result.LinksFailed) != 1 || result.LinksFailed[0] != "private/ref.md" {
		t.Fatal(result, e)
	}
	if _, e = eng.store.NoteMeta(ctx, v.ID, "to.md"); e != nil {
		t.Fatal("failure prevented publication", e)
	}
	body, e := os.ReadFile(filepath.Join(root, "private/ref.md"))
	if e != nil || string(body) != "[[from]]" {
		t.Fatal(string(body), e)
	}
}
func TestSourceRenameContinuesAfterCallerCancellationAndEngineJoins(t *testing.T) {
	eng, root := engineFixture(t)
	ctx := context.Background()
	v, e := eng.Register(ctx, "w", "Owned", &root, false)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = eng.WriteNote(ctx, "w", v.ID, "from.md", "# From", nil); e != nil {
		t.Fatal(e)
	}
	if _, e = eng.WriteNote(ctx, "w", v.ID, "ref.md", "[[from]]", nil); e != nil {
		t.Fatal(e)
	}
	moved, resume := make(chan struct{}), make(chan struct{})
	eng.mu.Lock()
	eng.renameHook = func() { close(moved); <-resume }
	eng.mu.Unlock()
	req, cancel := context.WithCancel(ctx)
	answer := make(chan error, 1)
	go func() { _, e := eng.Rename(req, "w", v.ID, "from.md", "to.md"); answer <- e }()
	select {
	case <-moved:
	case <-time.After(3 * time.Second):
		t.Fatal("move not reached")
	}
	cancel()
	select {
	case err := <-answer:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("caller stuck")
	}
	closed := make(chan struct{})
	go func() { eng.Close(); close(closed) }()
	select {
	case <-closed:
		t.Fatal("engine abandoned accepted rename")
	case <-time.After(20 * time.Millisecond):
	}
	close(resume)
	select {
	case <-closed:
	case <-time.After(3 * time.Second):
		t.Fatal("rename not joined")
	}
	body, e := os.ReadFile(filepath.Join(root, "ref.md"))
	if e != nil || string(body) != "[[to]]" {
		t.Fatal("rewrite abandoned", string(body), e)
	}
	if _, e = eng.store.NoteMeta(ctx, v.ID, "to.md"); e != nil {
		t.Fatal(e)
	}
}

func TestSourceRenameNeverRetargetsAmbiguousOrDottedNamesAndLeavesCode(t *testing.T) {
	eng, root := engineFixture(t)
	ctx := context.Background()
	v, e := eng.Register(ctx, "w", "Resolve safely", &root, false)
	if e != nil {
		t.Fatal(e)
	}
	for path, body := range map[string]string{"a/Old.md": "# Old", "c/Spec.md": "# Other spec", "c/x.md": "See [[Old]] and [[Release 1.2]].\n````\n```\n[[Old]]\n```\n````\n`` [[Old]] ``\n", "rel/Release 1.2.md": "# Release"} {
		if _, e = eng.WriteNote(ctx, "w", v.ID, path, body, nil); e != nil {
			t.Fatal(e)
		}
	}
	if _, e = eng.Rename(ctx, "w", v.ID, "a/Old.md", "b/Spec.md"); e != nil {
		t.Fatal(e)
	}
	raw, e := os.ReadFile(filepath.Join(root, "c/x.md"))
	if e != nil || !strings.HasPrefix(string(raw), "See [[b/Spec]] and") || !strings.Contains(string(raw), "```\n[[Old]]\n```") || !strings.Contains(string(raw), "`` [[Old]] ``") {
		t.Fatal(string(raw), e)
	}
	n, e := eng.Note(ctx, "w", v.ID, "c/x.md")
	if e != nil {
		t.Fatal(e)
	}
	for _, link := range n.Outgoing {
		if link.RawTarget == "b/Spec" && (link.DstPath == nil || *link.DstPath != "b/Spec.md") {
			t.Fatal("rewrite retargeted", link)
		}
	}
	result, e := eng.Rename(ctx, "w", v.ID, "rel/Release 1.2.md", "rel/Release 1.3.md")
	if e != nil || result.LinksUpdated != 1 {
		t.Fatal(result, e)
	}
	raw, e = os.ReadFile(filepath.Join(root, "c/x.md"))
	if e != nil || !strings.Contains(string(raw), "[[Release 1.3]]") {
		t.Fatal(string(raw), e)
	}
}
func TestSourceCaseOnlyRenamePrunesOldSpellingAndRefusesDistinctHardlink(t *testing.T) {
	eng, root := engineFixture(t)
	ctx := context.Background()
	v, e := eng.Register(ctx, "w", "Case", &root, false)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = eng.Rename(ctx, "w", v.ID, "runbooks/deploy.md", "runbooks/Deploy.md"); e != nil {
		t.Fatal(e)
	}
	if e = eng.Scan(ctx, v.ID); e != nil {
		t.Fatal(e)
	}
	listing, e := eng.Dir(ctx, "w", v.ID, "runbooks")
	if e != nil || len(listing.Entries) != 1 || listing.Entries[0].Path != "runbooks/Deploy.md" {
		t.Fatal(listing, e)
	}
	if e = os.Rename(filepath.Join(root, "runbooks/Deploy.md"), filepath.Join(root, "runbooks/deploy.md")); e != nil {
		t.Fatal(e)
	}
	if e = eng.Scan(ctx, v.ID); e != nil {
		t.Fatal(e)
	}
	listing, e = eng.Dir(ctx, "w", v.ID, "runbooks")
	if e != nil || len(listing.Entries) != 1 || listing.Entries[0].Path != "runbooks/deploy.md" {
		t.Fatal(listing, e)
	}
	// Distinct directory entries sharing one inode must never be mistaken for a
	// case-insensitive spelling alias merely because their lowercase names match.
	if _, e = eng.WriteNote(ctx, "w", v.ID, "Link.md", "# Linked", nil); e != nil {
		t.Fatal(e)
	}
	if e = os.Link(filepath.Join(root, "Link.md"), filepath.Join(root, "LINK.md")); e == nil {
		if _, e = eng.Rename(ctx, "w", v.ID, "Link.md", "LINK.md"); e == nil {
			t.Fatal("distinct hardlink overwritten")
		}
	} else if !os.IsExist(e) {
		t.Fatal(e)
	}
}

func TestSourceRenameFinalSymlinkReadQuirkUsesOnlyPrivateOutsideFixture(t *testing.T) {
	eng, root := engineFixture(t)
	ctx := context.Background()
	v, err := eng.Register(ctx, "w", "Source branch fixture", &root, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = eng.WriteNote(ctx, "w", v.ID, "target.md", "# Target", nil); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "owned-private-fixture.md")
	original := "# Owned private fixture\n[Target](../target.md)"
	if err = os.WriteFile(outside, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.Mkdir(filepath.Join(root, "one"), 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink(outside, filepath.Join(root, "one/link.md")); err != nil {
		t.Fatal(err)
	}
	if _, err = eng.Note(ctx, "w", v.ID, "one/link.md"); err == nil {
		t.Fatal("ordinary note read followed final symlink")
	}
	if _, err = eng.AssetPath(ctx, "w", v.ID, "one/link.md"); err == nil {
		t.Fatal("asset read escaped root")
	}
	result, err := eng.Rename(ctx, "w", v.ID, "one/link.md", "two/deep/link.md")
	if err != nil || result.LinksUpdated != 1 {
		t.Fatal(result, err)
	}
	moved := filepath.Join(root, "two/deep/link.md")
	info, err := os.Lstat(moved)
	if err != nil || !info.Mode().IsRegular() {
		t.Fatal(info, err)
	}
	raw, err := os.ReadFile(moved)
	if err != nil || string(raw) != "# Owned private fixture\n[Target](../../target.md)" {
		t.Fatal(string(raw), err)
	}
	raw, err = os.ReadFile(outside)
	if err != nil || string(raw) != original {
		t.Fatal("outside fixture changed", string(raw), err)
	}
}
