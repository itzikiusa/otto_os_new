package canvas

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"otto/internal/access"
	"otto/internal/agentrun"
	"otto/internal/core"
	"otto/internal/meta"
	"otto/internal/providerresolve"
	"otto/internal/sessionmanager"
	"otto/internal/workspaces"
)

func canvasAssistFixture(t *testing.T) (*canvasHTTPFixture, *Assist, AssistOptions) {
	t.Helper()
	f := canvasHTTPSetup(t)
	home := t.TempDir()
	registry := meta.NewRegistry(nil, meta.Host{LookupEnv: func(k string) (string, bool) { return home, k == "HOME" }})
	providers, e := providerresolve.New(f.store, registry)
	if e != nil {
		t.Fatal(e)
	}
	runs := agentrun.NewService(f.options.Manager)
	o := AssistOptions{Repo: f.repo, Manager: f.options.Manager, Runs: runs, Workspaces: workspaces.New(f.store), Providers: providers, Trust: sessionmanager.NewTrustStore(home), Roles: access.NewRoleChecker(f.store), Events: f.bus, DataDir: t.TempDir()}
	service, e := NewAssist(context.Background(), o)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		service.Close()
		if e := runs.Close(context.Background()); e != nil {
			t.Error(e)
		}
	})
	return f, service, o
}
func TestAssistRequiresActualDependenciesAndClosesAdmission(t *testing.T) {
	f, s, options := canvasAssistFixture(t)
	for i := 0; i < 10; i++ {
		o := options
		switch i {
		case 0:
			o.Repo = nil
		case 1:
			o.Manager = nil
		case 2:
			o.Runs = nil
		case 3:
			o.Workspaces = nil
		case 4:
			o.Providers = nil
		case 5:
			o.Trust = nil
		case 6:
			o.Roles = nil
		case 7:
			o.Events = nil
		case 8:
			o.DataDir = ""
		case 9:
			if service, e := NewAssist(nil, o); service != nil || e == nil {
				t.Fatal(service, e)
			}
			continue
		}
		if service, e := NewAssist(context.Background(), o); service != nil || e == nil {
			t.Fatal(i, service, e)
		}
	}
	s.Close()
	s.Close()
	if _, e := s.Stop(context.Background(), f.users["editor"], "missing"); e == nil {
		t.Fatal("closed service admitted work")
	}
}
func TestAssistBusyNeverLoadsAndScratchFailureReleasesClaim(t *testing.T) {
	f, s, o := canvasAssistFixture(t)
	scene := newCanvasScene(t, f.repoFixture, `{"format":"d2","source":"base"}`)
	dir := filepath.Join(o.DataDir, "canvas", scene.ID)
	if e := os.MkdirAll(dir, 0700); e != nil {
		t.Fatal(e)
	}
	path := filepath.Join(dir, "canvas.d2")
	if e := os.WriteFile(path, []byte("active draft"), 0600); e != nil {
		t.Fatal(e)
	}
	claim := canvasSceneSlots.Claim(scene.ID)
	_, e := s.Scene(context.Background(), f.users["editor"], scene.ID, AssistReq{Prompt: "next"})
	requireKind(t, e, core.Conflict)
	claim.Close()
	b, e := os.ReadFile(path)
	if e != nil || string(b) != "active draft" {
		t.Fatal(string(b), e)
	}
	if e = os.Remove(path); e != nil {
		t.Fatal(e)
	}
	if e = os.Mkdir(path, 0700); e != nil {
		t.Fatal(e)
	}
	_, e = s.Scene(context.Background(), f.users["editor"], scene.ID, AssistReq{Prompt: "next"})
	requireKind(t, e, core.Internal)
	next := canvasSceneSlots.Claim(scene.ID)
	if next == nil {
		t.Fatal("failed write retained claim")
	}
	next.Close()
}
func TestAssistStopAndPreviewValidationNeverStartAgents(t *testing.T) {
	f, s, o := canvasAssistFixture(t)
	scene := newCanvasScene(t, f.repoFixture, `{}`)
	running, e := s.Stop(context.Background(), f.users["editor"], scene.ID)
	if e != nil || running {
		t.Fatal(running, e)
	}
	claim := canvasSceneSlots.Claim(scene.ID)
	defer claim.Close()
	running, e = s.Stop(context.Background(), f.users["editor"], scene.ID)
	if e != nil || !running || !claim.Stopped() {
		t.Fatal(running, e)
	}
	_, e = s.Stop(context.Background(), f.users["viewer"], scene.ID)
	requireKind(t, e, core.Forbidden)
	_, e = s.Preview(context.Background(), f.users["editor"], AssistReq{Prompt: "x"})
	requireKind(t, e, core.Invalid)
	_, e = s.Preview(context.Background(), f.users["outsider"], AssistReq{Prompt: "x", WorkspaceID: ptr("w1")})
	requireKind(t, e, core.Forbidden)
	if _, e = os.Stat(filepath.Join(o.DataDir, "canvas", "preview")); !os.IsNotExist(e) {
		t.Fatal("invalid preview materialized scratch", e)
	}
}
func TestAssistCloseCancelsAndJoinsAdmittedBlockedRepositoryRead(t *testing.T) {
	f, s, _ := canvasAssistFixture(t)
	scene := newCanvasScene(t, f.repoFixture, `{}`)
	f.store.Reader.SetMaxOpenConns(1)
	conn, e := f.store.Reader.Conn(context.Background())
	if e != nil {
		t.Fatal(e)
	}
	defer conn.Close()
	baseline := f.store.Reader.Stats().WaitCount
	done := make(chan error, 1)
	go func() {
		_, e := s.Scene(context.Background(), f.users["editor"], scene.ID, AssistReq{Prompt: "x"})
		done <- e
	}()
	deadline := time.Now().Add(3 * time.Second)
	for f.store.Reader.Stats().WaitCount == baseline {
		if time.Now().After(deadline) {
			t.Fatal("fixture never blocked in actual reader pool")
		}
		time.Sleep(time.Millisecond)
	}
	joined := make(chan struct{})
	go func() { s.Close(); close(joined) }()
	select {
	case <-joined:
	case <-time.After(3 * time.Second):
		t.Fatal("Close did not cancel/join admitted work")
	}
	select {
	case e := <-done:
		if e == nil {
			t.Fatal("canceled read succeeded")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("canceled admitted call never returned")
	}
}
