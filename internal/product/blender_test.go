package product

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/identity"
	"otto/internal/productrepo"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type blenderMock struct {
	mu    sync.Mutex
	calls []BlenderCommand
	run   func(context.Context, BlenderCommand) (BlenderOutput, error)
}

func (m *blenderMock) Run(ctx context.Context, c BlenderCommand) (BlenderOutput, error) {
	m.mu.Lock()
	m.calls = append(m.calls, c)
	m.mu.Unlock()
	if m.run != nil {
		return m.run(ctx, c)
	}
	return BlenderOutput{Stdout: []byte("Blender 4.2.1 LTS\n"), ExitCode: 0}, nil
}
func TestBlenderVersionSource(t *testing.T) {
	for _, v := range []struct {
		s   string
		out *string
	}{{"Blender 4.2.1 LTS\n\tbuild date: 2024-08-19\n", blenderS("4.2.1")}, {"Blender 3.6.0\n", blenderS("3.6.0")}, {"not blender", nil}, {"", nil}} {
		got := ParseBlenderVersion(v.s)
		if (got == nil) != (v.out == nil) || got != nil && *got != *v.out {
			t.Fatal(v.s, got)
		}
	}
}
func TestBlenderCommandSource(t *testing.T) {
	c := BlenderRenderCommand("/opt/blender", "/j/scene.py", "/j", false)
	if c.Program != "/opt/blender" || strings.Join(c.Args, "|") != "-b|--python|/j/scene.py|--|--out|/j" || c.Dir != "/j" || c.Timeout != 120*time.Second {
		t.Fatal(c)
	}
	c = BlenderRenderCommand("/opt/blender", "/j/scene.py", "/j", true)
	if c.Program != "/usr/bin/sandbox-exec" || c.Args[0] != "-p" || !strings.Contains(c.Args[1], "(deny default)") || strings.Contains(c.Args[1], "network-outbound") || !strings.Contains(c.Args[1], "/j") || c.Args[2] != "/opt/blender" || strings.Join(c.Args[3:], "|") != "-b|--python|/j/scene.py|--|--out|/j" {
		t.Fatal(c)
	}
}
func TestBlenderRegistrySource(t *testing.T) {
	r := newBlenderRegistry()
	release, e := r.claim("artifact")
	if e != nil {
		t.Fatal(e)
	}
	if _, e = r.claim("artifact"); e == nil {
		t.Fatal("duplicate preparation")
	}
	other, e := r.claim("other")
	if e != nil {
		t.Fatal(e)
	}
	other()
	release()
	release, e = r.claim("artifact")
	if e != nil {
		t.Fatal(e)
	}
	release()
	now := chronotime.Now()
	old, _ := chronotime.FromTime(time.Now().Add(-2 * time.Hour))
	r.upsert(RenderJob{ID: "old", AttachmentID: "a", Status: "done", FinishedAt: &old})
	r.upsert(RenderJob{ID: "running", AttachmentID: "a1", Status: "running"})
	r.upsert(RenderJob{ID: "fresh", AttachmentID: "a2", WorkspaceID: "w", Status: "done", FinishedAt: &now})
	if _, ok := r.get("old"); ok {
		t.Fatal("expired")
	}
	if _, ok := r.get("running"); !ok {
		t.Fatal("lost running")
	}
	if _, ok := r.get("fresh"); !ok {
		t.Fatal("lost fresh")
	}
	if !r.inflight("a1") || r.inflight("a2") || r.inflight("a3") {
		t.Fatal("inflight")
	}
	r.update("running", func(j *RenderJob) { j.Status = "error" })
	j, _ := r.get("running")
	if j.Status != "error" {
		t.Fatal(j)
	}
	j, _ = r.get("fresh")
	raw, _ := json.Marshal(j)
	var v map[string]any
	json.Unmarshal(raw, &v)
	if _, ok := v["workspace_id"]; ok {
		t.Fatal("workspace exposed")
	}
	if v["status"] != "done" {
		t.Fatal(v)
	}
	if _, ok := v["finished_at"].(string); !ok {
		t.Fatal(v)
	}
	p1, e := r.permit()
	if e != nil {
		t.Fatal(e)
	}
	p2, e := r.permit()
	if e != nil {
		t.Fatal(e)
	}
	if _, e = r.permit(); e == nil {
		t.Fatal("third permit")
	}
	p1()
	p3, e := r.permit()
	if e != nil {
		t.Fatal(e)
	}
	p3()
	p2()
}
func blenderFixture(t *testing.T, m *blenderMock) (*BlenderService, productrepo.ProductStory, productrepo.ProductAttachment, string) {
	t.Helper()
	o, _ := runtimeFixture(t)
	bus, _ := events.NewBus(64)
	t.Cleanup(func() { bus.Close() })
	dir := t.TempDir()
	bin := filepath.Join(t.TempDir(), "blender")
	if e := os.WriteFile(bin, []byte("not an executable"), 0600); e != nil {
		t.Fatal(e)
	}
	s, e := NewBlenderService(BlenderOptions{Store: o.Store, Repository: o.Repository, Events: bus, DataDir: dir, Lifecycle: context.Background(), Paths: BlenderPaths{Override: &bin, SearchPath: blenderS(""), Bundle: ""}, Executor: m})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { s.Close(context.Background()) })
	story, e := o.Repository.CreateStory(context.Background(), productrepo.NewStory{WorkspaceID: "ws", SourceKind: "draft", Title: "Scene", CreatedBy: "owner"})
	if e != nil {
		t.Fatal(e)
	}
	relative := "scene.json"
	if e = os.WriteFile(filepath.Join(dir, relative), []byte(`{"type":"otto-scene3d","version":1,"objects":[]}`), 0600); e != nil {
		t.Fatal(e)
	}
	att, e := o.Repository.CreateAttachment(context.Background(), productrepo.NewAttachment{WorkspaceID: "ws", StoryID: story.ID, Filename: "scene.json", Mime: DesignScene3D.MIME(), StoragePath: relative, Kind: "design", Source: "user", CreatedBy: "owner"})
	if e != nil {
		t.Fatal(e)
	}
	return s, story, att, dir
}
func blenderS(s string) *string { return &s }
func TestBlenderDetectSourceCacheAndAbsence(t *testing.T) {
	m := &blenderMock{}
	s, _, _, _ := blenderFixture(t, m)
	one := s.Status(context.Background())
	two := s.Status(context.Background())
	if s.registry.cache == nil {
		t.Fatal("result cached")
	}
	if one.Installed != two.Installed {
		t.Fatal("cached installed flag differs")
	}
	if !one.Installed || one.Version == nil || *one.Version != "4.2.1" || one.Path == nil || two.Path == nil || *one.Path != *two.Path {
		t.Fatal(one, two)
	}
	if len(m.calls) != 1 || m.calls[0].Timeout != 10*time.Second {
		t.Fatal(m.calls)
	}
	s.options.Paths = BlenderPaths{Override: blenderS("/definitely-absent-otto-blender"), SearchPath: nil, Bundle: ""}
	s.registry.cache = nil
	absent := s.Status(context.Background())
	if !absent.Installed && absent.Version != nil {
		t.Fatal("absent version")
	}
	if absent.Installed && (absent.Path == nil || absent.Version == nil) {
		t.Fatal("installed shape")
	}
	if absent.Installed || absent.Version != nil || absent.Path != nil {
		t.Fatal(absent)
	}
}
func TestBlenderScriptAuthorityAndRawSourcePath(t *testing.T) {
	s, story, att, _ := blenderFixture(t, &blenderMock{})
	user := identity.User{ID: "owner", IsRoot: true}
	script, e := s.Script(context.Background(), user, story.ID, att.ID)
	if e != nil || script.Filename != "scene.blender.py" || !strings.Contains(script.Python, "scene.glb") {
		t.Fatal(script, e)
	}
	if _, e = s.Script(context.Background(), identity.User{ID: "stranger"}, story.ID, att.ID); e == nil {
		t.Fatal("unauthorized")
	}
	if _, e = s.Script(context.Background(), user, story.ID, "missing"); e == nil {
		t.Fatal("missing")
	}
}
func TestBlenderActualSQLiteOutputsAndAcceptedLifetime(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	m := &blenderMock{run: func(ctx context.Context, c BlenderCommand) (BlenderOutput, error) {
		close(entered)
		select {
		case <-release:
		case <-ctx.Done():
			return BlenderOutput{}, ctx.Err()
		}
		if e := os.WriteFile(filepath.Join(c.Dir, "render.png"), []byte{137, 80, 78, 71, 13, 10, 26, 10}, 0600); e != nil {
			return BlenderOutput{}, e
		}
		return BlenderOutput{ExitCode: 0}, nil
	}}
	s, story, att, dir := blenderFixture(t, m)
	ctx, cancel := context.WithCancel(context.Background())
	id, e := s.Render(ctx, identity.User{ID: "owner", IsRoot: true}, story.ID, att.ID)
	if e != nil {
		t.Fatal(e)
	}
	<-entered
	cancel()
	if _, e = s.Render(context.Background(), identity.User{ID: "owner", IsRoot: true}, story.ID, att.ID); e == nil {
		t.Fatal("duplicate")
	}
	close(release)
	deadline := time.Now().Add(time.Second)
	for {
		j, e := s.Job(context.Background(), identity.User{ID: "owner", IsRoot: true}, id)
		if e != nil {
			t.Fatal(e)
		}
		if j.FinishedAt != nil {
			if j.Status != "done" || len(j.Outputs) != 1 {
				t.Fatal(j)
			}
			out, e := s.options.Repository.GetAttachment(context.Background(), j.Outputs[0])
			if e != nil || out == nil || out.Source != "agent" || out.Kind != "design" || out.Filename != "scene.render.png" || out.SHA256 != nil || out.MetaJSON == nil || !strings.Contains(*out.MetaJSON, att.ID) {
				t.Fatal(out, e)
			}
			if _, e = os.Stat(filepath.Join(dir, out.StoragePath)); e != nil {
				t.Fatal(e)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("job did not finish")
		}
		time.Sleep(time.Millisecond)
	}
	if e = s.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
	if _, e = os.Stat(filepath.Join(dir, "product/blender_jobs", id)); !os.IsNotExist(e) {
		t.Fatal("scratch remains", e)
	}
}
func TestBlenderCloseCancelsAndJoinsExecutor(t *testing.T) {
	entered := make(chan struct{})
	exit := make(chan struct{})
	m := &blenderMock{run: func(ctx context.Context, c BlenderCommand) (BlenderOutput, error) {
		close(entered)
		<-ctx.Done()
		<-exit
		return BlenderOutput{}, ctx.Err()
	}}
	s, story, att, _ := blenderFixture(t, m)
	_, e := s.Render(context.Background(), identity.User{ID: "owner", IsRoot: true}, story.ID, att.ID)
	if e != nil {
		t.Fatal(e)
	}
	<-entered
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	if e = s.Close(ctx); !errors.Is(e, context.DeadlineExceeded) {
		t.Fatal("abandoned child", e)
	}
	close(exit)
	if e = s.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
	if _, e = s.Render(context.Background(), identity.User{IsRoot: true}, story.ID, att.ID); e == nil {
		t.Fatal("closed service accepted work")
	}
	if e = s.options.Store.Reader.PingContext(context.Background()); e != nil {
		t.Fatal("borrowed store closed", e)
	}
}
func TestBlenderRenderErrorTailSource(t *testing.T) {
	e := blenderRenderError(BlenderOutput{ExitCode: 7, Stderr: []byte("a\nb\n"), Stdout: []byte("x\ny\n")})
	var ce core.Error
	if !errors.As(e, &ce) || ce.Kind != core.Upstream || ce.Detail != "blender exited with exit status: 7: a\nb\nx\ny" {
		t.Fatal(e)
	}
}

type blenderNilFunction func()

func (blenderNilFunction) Run(context.Context, BlenderCommand) (BlenderOutput, error) {
	panic("typed nil executor called")
}
func TestBlenderRejectsAllTypedNilExecutors(t *testing.T) {
	s, _, _, _ := blenderFixture(t, &blenderMock{})
	o := s.options
	var fn blenderNilFunction
	o.Executor = fn
	if _, e := NewBlenderService(o); e == nil {
		t.Fatal("typed nil accepted")
	}
}

func TestBlenderOutputMetadataUsesJSONStringsNotGoLiterals(t *testing.T) {
	s, _, src, _ := blenderFixture(t, &blenderMock{})
	src.ID = "source<\x01>"
	out := t.TempDir()
	if e := os.WriteFile(filepath.Join(out, "render.png"), []byte{137, 80, 78, 71, 13, 10, 26, 10}, 0600); e != nil {
		t.Fatal(e)
	}
	ids, e := s.attachBlenderOutputs(context.Background(), src, out, "owner")
	if e != nil || len(ids) != 1 {
		t.Fatal(ids, e)
	}
	row, e := s.options.Repository.GetAttachment(context.Background(), ids[0])
	if e != nil || row == nil || row.MetaJSON == nil {
		t.Fatal(row, e)
	}
	var v map[string]any
	if e = json.Unmarshal([]byte(*row.MetaJSON), &v); e != nil || v["derived_from"] != src.ID || v["group"] != "Renders" || strings.Contains(*row.MetaJSON, `\u003c`) {
		t.Fatal("source serde string/JSON mismatch", *row.MetaJSON, e)
	}
}
