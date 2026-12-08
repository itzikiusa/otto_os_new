//go:build darwin || linux

package proofhttp

import (
	"context"
	"os"
	"otto/internal/auth"
	"otto/internal/identity"
	"path/filepath"
	"strings"
	"testing"
)

func TestSourceAssembleCanonicalCWDConfinesMemberAndAgent(t *testing.T) {
	f := actualHTTPFixture(t)
	root, outside := t.TempDir(), t.TempDir()
	if _, err := f.store.Writer.Exec(`UPDATE workspaces SET root_path=? WHERE id='ws'`, root); err != nil {
		t.Fatal(err)
	}
	id := newHTTPPack(t, f, "manual", "path-policy")
	pack, err := f.handler.repo.GetPack(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	member := auth.Context{EffectiveUser: identity.User{ID: "editor"}}
	if err = f.handler.requireAssembleCWD(context.Background(), member, pack, root); err != nil {
		t.Fatal(err)
	}
	if err = f.handler.requireAssembleCWD(context.Background(), member, pack, outside); err == nil {
		t.Fatal("outside workspace admitted")
	}
	link := filepath.Join(root, "escape")
	if err = os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	if err = f.handler.requireAssembleCWD(context.Background(), member, pack, link); err == nil {
		t.Fatal("symlink escape admitted")
	}
	humanRoot := auth.Context{EffectiveUser: identity.User{ID: "root", IsRoot: true}}
	if err = f.handler.requireAssembleCWD(context.Background(), humanRoot, pack, filepath.Join(outside, "nonexistent")); err != nil {
		t.Fatal("source human root exception lost", err)
	}
	session := "agent"
	humanRoot.ManagedSessionID = &session
	if err = f.handler.requireAssembleCWD(context.Background(), humanRoot, pack, outside); err == nil {
		t.Fatal("agent root escaped")
	}
	if _, err = f.store.Writer.Exec(`INSERT INTO repos(id,workspace_id,name,path,created_at) VALUES('registered','ws','private',?,'2026-10-01T00:00:00Z')`, outside); err != nil {
		t.Fatal(err)
	}
	if err = f.handler.requireAssembleCWD(context.Background(), member, pack, outside); err != nil {
		t.Fatal("registered repo refused", err)
	}
}

func TestActualProofHTTPAssembleWithoutCWDOnlyRecomputes(t *testing.T) {
	f := actualHTTPFixture(t)
	id := newHTTPPack(t, f, "manual", "empty-assemble")
	w := f.request(t, "editor", "POST", "/api/v1/proof-packs/"+id+"/assemble", `{}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"assembled":{"diff":null,"commands":[]}`) {
		t.Fatal(w.Code, w.Body.String())
	}
}
