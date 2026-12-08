package designassist

import (
	"context"
	"encoding/json"
	"os"
	"otto/internal/core"
	"otto/internal/designhall"
	"otto/internal/identity"
	"otto/internal/workspaces"
	"path/filepath"
	"strings"
	"testing"
)

func privateTurnJob(t *testing.T, mode Mode) (*designTurn, designhall.SaveResult) {
	t.Helper()
	o := privateRuntimeOptions(t)
	r, e := New(context.Background(), o)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { _ = r.Close(context.Background()) })
	a := graphArtifact(t, o.Design, "w", "Target", "<p>base</p>")
	adapter, e := AdapterFor("html", []byte("<p>base</p>"))
	if e != nil {
		t.Fatal(e)
	}
	work := o.Design.WorkFile(a.Artifact)
	target := newDesignTurn(turnJob{runtime: r, ws: workspaces.Workspace{ID: "w"}, user: identity.User{ID: "u"}, artifact: a.Artifact, turnID: "turn-fixture", mode: mode, branch: "main", provider: "claude", adapter: adapter, dir: filepath.Dir(*work), agentPath: *work, workFile: work, baseDoc: []byte("<p>base</p>"), baseSource: "<p>base</p>", baseVersion: a.Artifact.HeadVersionID, userPrompt: "Make it better", prompt: "actual typed source target"})
	t.Cleanup(target.close)
	return target, a
}
func TestTurnTargetActualMainCommitCitationsAndSignal(t *testing.T) {
	target, a := privateTurnJob(t, Refine)
	ctx := context.Background()
	s := target.job.runtime.o.Design
	ref := graphArtifact(t, s, "w", "Reference", "<p>ref</p>")
	target.job.offered = []designhall.OfferedRef{{Label: "R1", ArtifactID: ref.Artifact.ID, VersionID: &ref.Version.ID, Seq: &ref.Version.Seq}}
	if e := os.WriteFile(target.job.agentPath, []byte("<p>agent</p>"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(target.job.dir, "findings.json"), []byte(`[{"rule":"contrast"}]`), 0600); e != nil {
		t.Fatal(e)
	}
	p, e := target.Parse(ctx, "Improved using [R1] and [R9].")
	if e != nil {
		t.Fatal(e)
	}
	out, e := target.Apply(ctx, p, "fixture-session")
	if e != nil || out.Status != "done" || out.VersionID == nil || len(out.Citations.Cited) != 1 || len(out.Citations.Unverified) != 1 || len(out.Findings) != 1 {
		t.Fatal(out, e)
	}
	fresh, e := s.Store().RequireArtifact(ctx, a.Artifact.ID)
	if e != nil {
		t.Fatal(e)
	}
	_, b, e := s.HeadContent(ctx, fresh)
	if e != nil || string(b) != "<p>agent</p>" {
		t.Fatal(string(b), e)
	}
	links, e := s.Store().LinksOut(ctx, a.Artifact.ID)
	if e != nil || len(links) != 1 || links[0].DstID != ref.Artifact.ID || links[0].PinnedVersionID == nil || *links[0].PinnedVersionID != ref.Version.ID {
		t.Fatal(links, e)
	}
	signals, e := s.Store().ListSignals(ctx, nil, &a.Artifact.ID, ptr("agent_draft"), nil, 10)
	if e != nil || len(signals) != 1 {
		t.Fatal(signals, e)
	}
}
func TestTurnTargetConflictKeepsActualSideVersionAndHumanFiles(t *testing.T) {
	target, a := privateTurnJob(t, Refine)
	ctx := context.Background()
	s := target.job.runtime.o.Design
	if e := os.WriteFile(target.job.agentPath, []byte("<p>draft</p>"), 0600); e != nil {
		t.Fatal(e)
	}
	p, e := target.Parse(ctx, "Revised draft.")
	if e != nil {
		t.Fatal(e)
	}
	_, e = s.CommitBytes(ctx, a.Artifact, []byte("<p>human</p>"), designhall.SaveOptions{Base: a.Artifact.HeadVersionID, Kind: "autosave", Author: designhall.UserAuthor("u"), Provenance: json.RawMessage(`{}`), Validate: true, Change: "content"})
	if e != nil {
		t.Fatal(e)
	}
	out, e := target.Apply(ctx, p, "fixture-session")
	if e != nil || out.Status != "conflict" || out.VersionID == nil || out.Error == nil {
		t.Fatal(out, e)
	}
	v, e := s.Store().GetVersion(ctx, *out.VersionID)
	if e != nil || v == nil || v.Branch != "variant/turn-fixture/1" {
		t.Fatal(v, e)
	}
	b, e := s.VersionBytes(ctx, *v)
	if e != nil || string(b) != "<p>draft</p>" {
		t.Fatal(string(b), e)
	}
	fresh, e := s.Store().RequireArtifact(ctx, a.Artifact.ID)
	if e != nil {
		t.Fatal(e)
	}
	_, b, e = s.HeadContent(ctx, fresh)
	if e != nil || string(b) != "<p>human</p>" {
		t.Fatal(string(b), e)
	}
	b, e = os.ReadFile(target.job.agentPath)
	if e != nil || string(b) != "<p>human</p>" {
		t.Fatal(string(b), e)
	}
}
func TestTurnTargetCritiqueRestoreAndInvalidUTF8Partial(t *testing.T) {
	target, _ := privateTurnJob(t, Critique)
	ctx := context.Background()
	if e := os.WriteFile(target.job.agentPath, []byte("unwanted edit"), 0600); e != nil {
		t.Fatal(e)
	}
	p, e := target.Parse(ctx, "Critique only.")
	if e != nil {
		t.Fatal(e)
	}
	out, e := target.Apply(ctx, p, "fixture-session")
	if e != nil || out.Status != "unchanged" || out.VersionID != nil {
		t.Fatal(out, e)
	}
	b, e := os.ReadFile(target.job.agentPath)
	if e != nil || string(b) != "<p>base</p>" {
		t.Fatal(string(b), e)
	}
	target.job.mode = Refine
	if e = os.WriteFile(target.job.agentPath, []byte{0xff}, 0600); e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(filepath.Join(target.job.dir, "findings.json"), []byte(`[{"rule":"kept"}]`), 0600); e != nil {
		t.Fatal(e)
	}
	_, e = target.Parse(ctx, "Partial findings [R9].")
	contextKind(t, e, core.Invalid)
	partial := target.partialOutcome()
	if len(partial.Findings) != 1 || len(partial.Citations.Unverified) != 1 || partial.Message == nil {
		t.Fatal(partial)
	}
}
func TestTurnTargetSourceFenceFallbackAndModelMetadata(t *testing.T) {
	target, _ := privateTurnJob(t, Refine)
	ctx := context.Background()
	p, e := target.Parse(ctx, "Saved.\n```html\n<p>fenced</p>\n```")
	if e != nil {
		t.Fatal(e)
	}
	out, e := target.Apply(ctx, p, "fixture-session")
	if e != nil || out.Status != "done" {
		t.Fatal(out, e)
	}
	target.job.model = ptr(" model-x ")
	turn := target.Turn(target.Prompt())
	var meta map[string]any
	if e = json.Unmarshal(turn.Request.Meta, &meta); e != nil || meta["model"] != "model-x" || meta["source"] != "design_assist" || meta["artifact_id"] != target.job.artifact.ID || turn.DoneFile == nil || !strings.Contains(turn.Request.Prompt, "LAST OF ALL") {
		t.Fatal(turn, meta, e)
	}
	if *target.TurnCap() != TurnCap {
		t.Fatal("source cap")
	}
}
