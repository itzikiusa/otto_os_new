package product

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"otto/internal/agentrun"
	"otto/internal/events"
	"otto/internal/identity"
	"otto/internal/productrepo"
	"otto/internal/workspaces"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func mockupFixture(t *testing.T) (*MockupAssist, refinementAuthorityFixture) {
	t.Helper()
	f := privateRefinementAuthorityFixture(t)
	r := f.refinement.options.Runtime
	h := r.options.Host.options
	media, e := NewMediaService(MediaOptions{Store: h.Store, Repository: h.Repository, Events: h.Events, DataDir: f.refinement.options.DataDir})
	if e != nil {
		t.Fatal(e)
	}
	m, e := NewMockupAssist(MockupAssistOptions{Runtime: r, Media: media, Providers: f.refinement.options.Providers, Registry: f.refinement.options.Registry})
	if e != nil {
		t.Fatal(e)
	}
	return m, f
}
func TestMockupTargetCreateAndRefineUseActualSQLMIMEAndSeparateStorageID(t *testing.T) {
	m, f := mockupFixture(t)
	ctx := context.Background()
	a, created, format, current, sid, e := m.resolveTarget(ctx, f.story, f.user.ID, MockupAssistRequest{})
	if e != nil || !created || format != DesignHTML || sid != nil || !strings.Contains(current, "<!doctype html>") {
		t.Fatal(a, created, format, sid, e)
	}
	if a.Source != "agent" || a.Kind != "mockup" || strings.Contains(a.StoragePath, a.ID) {
		t.Fatal(a)
	}
	wrong := "not-a-format"
	a2, new2, f2, c2, _, e := m.resolveTarget(ctx, f.story, f.user.ID, MockupAssistRequest{MockupID: &a.ID, Format: &wrong})
	if e != nil || new2 || f2 != DesignHTML || c2 != current || a2.ID != a.ID {
		t.Fatal(a2, e)
	}
	other := f.story
	other.ID = "other"
	if _, _, _, _, _, e = m.resolveTarget(ctx, other, f.user.ID, MockupAssistRequest{MockupID: &a.ID}); e == nil {
		t.Fatal("cross-story")
	}
}
func TestMockupTargetUsesStoredSessionAndFallsBackForMissingFile(t *testing.T) {
	m, f := mockupFixture(t)
	ctx := context.Background()
	a, _, _, _, _, e := m.resolveTarget(ctx, f.story, f.user.ID, MockupAssistRequest{})
	if e != nil {
		t.Fatal(e)
	}
	meta := `{"assist_session_id":"saved"}`
	a, e = m.options.Media.PublishContent(ctx, a, []byte("<p>saved</p>"), true, &meta)
	if e != nil {
		t.Fatal(e)
	}
	_, _, _, current, sid, e := m.resolveTarget(ctx, f.story, f.user.ID, MockupAssistRequest{MockupID: &a.ID})
	if e != nil || current != "<p>saved</p>" || sid == nil || *sid != "saved" {
		t.Fatal(current, sid, e)
	}
	os.Remove(filepath.Join(m.options.Media.options.DataDir, a.StoragePath))
	_, _, _, current, _, e = m.resolveTarget(ctx, f.story, f.user.ID, MockupAssistRequest{MockupID: &a.ID})
	if e != nil || current != DesignHTML.BaseStub(f.story.Title) {
		t.Fatal(current, e)
	}
}

type mockupPrivateRunner struct {
	onTurn func(agentrun.AgentTurn)
	reply  string
	err    error
}

func (r mockupPrivateRunner) RunAgentTurn(_ context.Context, q agentrun.AgentTurn) (agentrun.TurnResult, error) {
	r.onTurn(q)
	if q.Request.OnReady != nil {
		q.Request.OnReady("actual-private-session")
	}
	return agentrun.TurnResult{SessionID: "actual-private-session", Reply: r.reply}, r.err
}
func (mockupPrivateRunner) KillSession(context.Context, string) error { return nil }
func TestMockupSharedJobPersistsActualRevisionSessionAndEvents(t *testing.T) {
	m, f := mockupFixture(t)
	ctx := context.Background()
	a, _, format, current, _, e := m.resolveTarget(ctx, f.story, f.user.ID, MockupAssistRequest{})
	if e != nil {
		t.Fatal(e)
	}
	dir := t.TempDir()
	ws, e := workspaces.New(m.options.Runtime.options.Host.options.Store).Get(ctx, f.story.WorkspaceID)
	if e != nil {
		t.Fatal(e)
	}
	target := &mockupTurn{owner: m, story: f.story, user: f.user, ws: ws, att: a, format: format, current: current, provider: "claude", request: MockupAssistRequest{Prompt: "settings", Model: ptr(" model ")}, dir: dir, file: filepath.Join(dir, format.FileName())}
	sub := m.options.Media.options.Events.Subscribe()
	defer sub.Close()
	claim, e := claimMockup(a.ID)
	if e != nil {
		t.Fatal(e)
	}
	defer claim.Close()
	out := agentrun.RunAssistJob(ctx, mockupPrivateRunner{reply: "```html\n<p>result</p>\n```", onTurn: func(q agentrun.AgentTurn) {
		var meta map[string]any
		json.Unmarshal(q.Request.Meta, &meta)
		if meta["source"] != "mockup_assist" || meta["model"] != "model" || q.Request.CWD != dir || q.Request.Title != "Mockup: "+f.story.Title || q.DoneFile != nil || q.QuietDone != nil {
			t.Fatal(q, meta)
		}
	}}, target, claim)
	if out.Kind != agentrun.AssistApplied || out.Applied == nil {
		t.Fatal(out)
	}
	stored, e := m.options.Media.Read(ctx, *out.Applied)
	if e != nil || string(stored) != "<p>result</p>" {
		t.Fatal(string(stored), e)
	}
	var meta map[string]any
	json.Unmarshal([]byte(*out.Applied.MetaJSON), &meta)
	if meta["assist_session_id"] != "actual-private-session" || meta["format"] != "html" || meta["group"] != "Screens" {
		t.Fatal(meta)
	}
	ev, e := sub.TryRecv()
	if e != nil {
		t.Fatal(e)
	}
	if _, ok := ev.(events.MockupSessionStarted); !ok {
		t.Fatal(ev)
	}
	ev, e = sub.TryRecv()
	if e != nil {
		t.Fatal(e)
	}
	if _, ok := ev.(events.MockupUpdated); !ok {
		t.Fatal(ev)
	}
}
func TestMockupInvalidSceneKeepsPriorAndLiveDoesNotBroadcast(t *testing.T) {
	m, f := mockupFixture(t)
	target := &mockupTurn{owner: m, story: f.story, user: identity.User{}, att: productrepo.ProductAttachment{Mime: DesignScene3D.MIME()}, format: DesignScene3D, current: DesignScene3D.BaseStub("T"), file: filepath.Join(t.TempDir(), "scene.json")}
	sub := m.options.Media.options.Events.Subscribe()
	defer sub.Close()
	target.OnLive([]byte("{}"))
	target.OnLive([]byte{255})
	if _, e := sub.TryRecv(); e == nil {
		t.Fatal("invalid preview")
	}
	b, e := target.Parse(context.Background(), "```json\n{}\n```")
	if e != nil || string(b) != target.current {
		t.Fatal(string(b), e)
	}
}

func TestMockupFailureStagesCleanOnlySourceOwnedNewArtifacts(t *testing.T) {
	for _, created := range []bool{false, true} {
		for _, stage := range []agentrun.AssistStage{agentrun.AssistLoad, agentrun.AssistTurn, agentrun.AssistDeadline, agentrun.AssistParse, agentrun.AssistApply} {
			t.Run(string(stage)+fmt.Sprint(created), func(t *testing.T) {
				m, f := mockupFixture(t)
				ctx := context.Background()
				a, _, _, _, _, e := m.resolveTarget(ctx, f.story, f.user.ID, MockupAssistRequest{})
				if e != nil {
					t.Fatal(e)
				}
				dir := t.TempDir()
				wantErr := errors.New("stage failure")
				_, e = m.finishMockup(ctx, a, created, dir, agentrun.AssistOutcome[productrepo.ProductAttachment]{Kind: agentrun.AssistFailed, Stage: stage, Err: wantErr})
				if !errors.Is(e, wantErr) {
					t.Fatal(e)
				}
				row, e := f.repo.GetAttachment(ctx, a.ID)
				remove := created && (stage == agentrun.AssistLoad || stage == agentrun.AssistTurn || stage == agentrun.AssistDeadline)
				if e != nil || (row == nil) != remove {
					t.Fatal("row cleanup", row, e)
				}
				_, e = os.Stat(dir)
				if os.IsNotExist(e) != (stage == agentrun.AssistTurn || stage == agentrun.AssistDeadline) {
					t.Fatal("scratch cleanup", e)
				}
			})
		}
	}
}
func TestMockupRuntimeAdmissionCancelsAndJoinsBeforeBorrowersClose(t *testing.T) {
	m, _ := mockupFixture(t)
	ctx, release, e := m.admit(context.Background())
	if e != nil {
		t.Fatal(e)
	}
	done := make(chan error, 1)
	go func() { done <- m.options.Runtime.Close(context.Background()) }()
	select {
	case <-ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("not canceled")
	}
	select {
	case <-done:
		t.Fatal("unjoined work")
	default:
	}
	release()
	if e = <-done; e != nil {
		t.Fatal(e)
	}
	if _, _, e = m.admit(context.Background()); e == nil {
		t.Fatal("late admission")
	}
}
