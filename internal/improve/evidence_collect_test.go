package improve

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"otto/internal/activitymodel"
	"otto/internal/activityrepo"
	"otto/internal/core"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/transcript"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func evidenceSession(t *testing.T, e *Engine, f *feedbackFixture, provider string) sessionmodel.Session {
	t.Helper()
	uid := core.NewID()
	_, x := f.s.Writer.Exec(`INSERT INTO users(id,username,password_hash,display_name,is_root,created_at) VALUES(?,?,?,?,0,?)`, uid, uid, "x", uid, timestamp())
	if x != nil {
		t.Fatal(x)
	}
	s, x := e.sessions.Create(context.Background(), sessionsrepo.NewSession{WorkspaceID: f.ws, Kind: sessionmodel.Agent, Provider: provider, Title: "learning", CWD: f.root, CreatedBy: uid, Meta: json.RawMessage(`{}`)})
	if x != nil {
		t.Fatal(x)
	}
	return s
}
func trailEvidence(t *testing.T, f *feedbackFixture, s sessionmodel.Session, source, kind, summary string) {
	t.Helper()
	_, x := activityrepo.New(f.s).AppendTrail(context.Background(), activityrepo.NewTrail{SessionID: s.ID, WorkspaceID: f.ws, Source: activitymodel.TrailSource(source), Kind: activitymodel.TrailKind(kind), Level: activitymodel.TrailLevel("info"), Summary: summary})
	if x != nil {
		t.Fatal(x)
	}
}
func TestEvidenceCollectMergesLaggingTrailAndRetainsSafeSkillNames(t *testing.T) {
	t.Parallel()
	e, f := manualEngine(t)
	s := evidenceSession(t, e, f, "claude")
	p := filepath.Join(f.root, "claude.jsonl")
	writeEvidence(t, p, `{"type":"assistant","message":{"role":"assistant","content":"Previous assistant answer has flushed"}}`+"\n")
	if x := e.sessions.SetTranscriptPath(context.Background(), s.ID, p); x != nil {
		t.Fatal(x)
	}
	trailEvidence(t, f, s, "agent", "skill", "correctness-review")
	trailEvidence(t, f, s, "user", "prompt", "Latest user correction has not flushed yet")
	batch, x := e.collectEvidence(context.Background(), s, json.RawMessage(`null`), 24)
	if x != nil {
		t.Fatal(x)
	}
	if batch.Digest == nil || !strings.Contains(batch.Digest.Text, "Latest user correction") || !strings.Contains(batch.Digest.Text, "Previous assistant") || !reflect.DeepEqual(batch.Digest.SkillsUsed, []string{"correctness-review"}) {
		t.Fatalf("%+v", batch.Digest)
	}
	again, x := e.collectEvidence(context.Background(), s, batch.Checkpoint, 24)
	if x != nil || again.Digest != nil {
		t.Fatalf("repeat %+v %v", again.Digest, x)
	}
	writeEvidence(t, p, `{"type":"user","message":{"role":"user","content":"Later correction"}}`+"\n")
	again, x = e.collectEvidence(context.Background(), s, batch.Checkpoint, 24)
	if x != nil || again.Digest == nil || !reflect.DeepEqual(again.Digest.SkillsUsed, []string{"correctness-review"}) {
		t.Fatalf("safe name lost %+v %v", again.Digest, x)
	}
}
func TestEvidenceCollectProviderNeutralFiltersBeforeLimit(t *testing.T) {
	t.Parallel()
	e, f := manualEngine(t)
	s := evidenceSession(t, e, f, "agy")
	trailEvidence(t, f, s, "user", "note", "Correction from Gemini session: keep user work intact")
	// Tool-heavy trails must not push the earlier intentional correction out.
	for i := 0; i < 105; i++ {
		trailEvidence(t, f, s, "agent", "tool", fmt.Sprintf("tool %d", i))
	}
	batch, x := e.collectEvidence(context.Background(), s, json.RawMessage(`{}`), 1)
	if x != nil || batch.Digest == nil || !strings.Contains(batch.Digest.Text, "Correction from Gemini") {
		t.Fatalf("%+v %v", batch.Digest, x)
	}
	again, x := e.collectEvidence(context.Background(), s, batch.Checkpoint, 1)
	if x != nil || again.Digest != nil {
		t.Fatalf("duplicate %+v %v", again.Digest, x)
	}
}
func TestEvidenceCheckpointSourceDefaultsAndSafeNameCap(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{`null`, `{"offset":-1}`, `{"skills":null}`, `{"path":null}`, `{"file_len":18446744073709551616}`} {
		if c := decodeEvidenceCheckpoint(json.RawMessage(raw)); c.Offset != 0 || c.Path != "" || len(c.Skills) != 0 {
			t.Fatalf("%s %+v", raw, c)
		}
	}
	c := decodeEvidenceCheckpoint(json.RawMessage(`{"offset":1,"offset":2,"unknown":true,"skills":["a"]}`))
	if c.Offset != 2 || !reflect.DeepEqual(c.Skills, []string{"a"}) {
		t.Fatalf("Value last wins %+v", c)
	}
	e, f := manualEngine(t)
	s := evidenceSession(t, e, f, "agy")
	trailEvidence(t, f, s, "user", "note", "Please use $correctness-review")
	skills := []string{"../escape", "סוד", "", "ok_name"}
	for i := 0; i < 70; i++ {
		skills = append(skills, fmt.Sprintf("skill-%d", i))
	}
	raw, _ := json.Marshal(map[string]any{"skills": skills})
	b, x := e.collectEvidence(context.Background(), s, raw, 1)
	if x != nil || b.Digest == nil || len(b.Digest.SkillsUsed) != 64 || b.Digest.SkillsUsed[0] != "correctness-review" || b.Digest.SkillsUsed[1] != "ok_name" {
		t.Fatalf("%+v %v", b.Digest, x)
	}
}
func TestEvidenceMissingPersistedFileFallsBackOnlyCapturedIsolatedRoots(t *testing.T) {
	t.Parallel()
	e, f := manualEngine(t)
	e.roots = transcript.RootsEnv{Isolated: true}
	s := evidenceSession(t, e, f, "claude")
	id := "private-provider-session"
	s.ProviderSessionID = &id
	// The test deliberately supplies no transcript files under captured roots.
	if x := e.sessions.SetTranscriptPath(context.Background(), s.ID, filepath.Join(f.root, "missing")); x != nil {
		t.Fatal(x)
	}
	b, x := e.collectEvidence(context.Background(), s, json.RawMessage(`null`), 24)
	if x != nil || b.Digest != nil {
		t.Fatalf("%+v %v", b.Digest, x)
	}
}

func TestEvidenceCapturedLibraryParentPreservesSymlinkDotDot(t *testing.T) {
	t.Parallel()
	e, f := manualEngine(t)
	e.roots = transcript.RootsEnv{Isolated: true}
	s := evidenceSession(t, e, f, "claude")
	id := "private-provider-session"
	s.ProviderSessionID = &id
	other := t.TempDir()
	nested := filepath.Join(other, "nested")
	if x := os.MkdirAll(nested, 0700); x != nil {
		t.Fatal(x)
	}
	link := filepath.Join(f.root, "link")
	if x := os.Symlink(nested, link); x != nil {
		t.Fatal(x)
	}
	e.o.LibraryRoot = link + "/../library"
	data := link + "/.."
	roots := e.roots.ForSession(map[string]any{}, f.home, nil, &data)
	p := transcript.JoinPath(roots.Claude[0].Dir, transcript.EncodeCWD(s.CWD), id+".jsonl")
	if x := os.MkdirAll(*transcript.ParentPath(p), 0700); x != nil {
		t.Fatal(x)
	}
	writeEvidence(t, p, `{"type":"user","message":{"role":"user","content":"Source physical parent evidence"}}`+"\n")
	b, x := e.collectEvidence(context.Background(), s, json.RawMessage(`null`), 24)
	if x != nil || b.Digest == nil || !strings.Contains(b.Digest.Text, "Source physical parent evidence") {
		t.Fatalf("%+v %v", b.Digest, x)
	}
}
