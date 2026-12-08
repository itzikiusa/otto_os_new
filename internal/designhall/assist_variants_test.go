package designhall

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"otto/internal/core"
	"testing"
)

func TestDesignVariantSourceBranchNames(t *testing.T) {
	if VariantBranchName("r1", 2) != "variant/r1/2" || VariantRunPrefix("r1") != "variant/r1/" {
		t.Fatal("branch naming")
	}
	run, k, ok := ParseVariantBranch("variant/r1/2")
	if !ok || run != "r1" || k != 2 {
		t.Fatal(run, k, ok)
	}
	for _, v := range []string{"main", "variant//2", "variant/r1/0", "variant/r1/x", "variant/a/b/3"} {
		if _, _, ok := ParseVariantBranch(v); ok {
			t.Fatal(v)
		}
	}
}
func TestDesignVariantSourceHeadUntouchedAndAccept(t *testing.T) {
	s, sub := privateService(t)
	ctx := context.Background()
	a := createContent(t, s, "html", "Hero", []byte("<h1>v1</h1>")).Artifact
	base := a.HeadVersionID
	wf := s.WorkFile(a)
	drainDesign(sub)
	ids := []string{}
	for i, d := range []string{"defaults", "explore", "calm"} {
		k := uint64(i + 1)
		sid := fmt.Sprintf("s%d", k)
		p, _ := json.Marshal(map[string]any{"assist": map[string]any{"direction": d}})
		v, e := s.CommitVariant(ctx, a, []byte(fmt.Sprintf("<h1>variant %d</h1>", k)), "run1", k, base, Author{Kind: "agent", ID: "u1", SessionID: &sid}, fmt.Sprintf("Draft %d", k), p)
		if e != nil {
			t.Fatal(e)
		}
		if v.Branch != fmt.Sprintf("variant/run1/%d", k) || v.ParentVersionID == nil || *v.ParentVersionID != *base {
			t.Fatal(v)
		}
		ids = append(ids, v.ID)
	}
	now, e := s.Store().RequireArtifact(ctx, a.ID)
	if e != nil || now.HeadVersionID == nil || *now.HeadVersionID != *base {
		t.Fatal(now, e)
	}
	b, e := os.ReadFile(*wf)
	if e != nil || string(b) != "<h1>v1</h1>" {
		t.Fatal(string(b), e)
	}
	vs, e := s.VariantVersions(ctx, a.ID, "run1")
	if e != nil || len(vs) != 3 {
		t.Fatal(vs, e)
	}
	if ev := drainDesign(sub); len(ev) != 0 {
		t.Fatalf("side versions emitted main events: %#v", ev)
	}
	_, e = s.CommitVariant(ctx, a, []byte("<p/>"), "run1", 9, nil, Author{Kind: "agent", ID: "u1"}, "", json.RawMessage(`{}`))
	if e == nil {
		t.Fatal("bad index accepted")
	}
	out, e := s.AcceptVariant(ctx, a.ID, ids[1], UserAuthor("u1"), false)
	if e != nil {
		t.Fatal(e)
	}
	if out.RunID != "run1" || out.Saved.Version.Branch != "main" || out.Saved.Version.ParentVersionID == nil || *out.Saved.Version.ParentVersionID != *base || len(out.Rejected) != 2 {
		t.Fatal(out)
	}
	_, b, e = s.HeadContent(ctx, out.Saved.Artifact)
	if e != nil || string(b) != "<h1>variant 2</h1>" {
		t.Fatal(string(b), e)
	}
	b, e = os.ReadFile(*wf)
	if e != nil || string(b) != "<h1>variant 2</h1>" {
		t.Fatal(string(b), e)
	}
	var p map[string]any
	if e = json.Unmarshal(out.Saved.Version.Provenance, &p); e != nil || p["accepted_variant"].(map[string]any)["k"] != float64(2) {
		t.Fatal(p, e)
	}
	accepted, e := s.Store().ListSignals(ctx, nil, &a.ID, str("variant_accepted"), nil, 10)
	if e != nil || len(accepted) != 1 {
		t.Fatal(accepted, e)
	}
	if e = json.Unmarshal(accepted[0].Payload, &p); e != nil || p["direction"] != "explore" {
		t.Fatal(p, e)
	}
	rejected, e := s.Store().ListSignals(ctx, nil, &a.ID, str("variant_rejected"), nil, 10)
	if e != nil || len(rejected) != 2 {
		t.Fatal(rejected, e)
	}
	_, e = s.AcceptVariant(ctx, a.ID, ids[0], UserAuthor("u1"), true)
	errKind(t, e, core.Conflict)
	_, e = s.AcceptVariant(ctx, a.ID, out.Saved.Version.ID, UserAuthor("u1"), false)
	errKind(t, e, core.Invalid)
}
func TestDesignVariantSourceMovedHeadRequiresForce(t *testing.T) {
	s, _ := privateService(t)
	ctx := context.Background()
	a := createContent(t, s, "html", "Hero", []byte("<h1>v1</h1>")).Artifact
	v, e := s.CommitVariant(ctx, a, []byte("<h1>alt</h1>"), "r2", 1, a.HeadVersionID, Author{Kind: "agent", ID: "u1"}, "Alt", json.RawMessage(`{}`))
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.CommitBytes(ctx, a, []byte("<h1>human</h1>"), saveOptions(nil, UserAuthor("u1"))); e != nil {
		t.Fatal(e)
	}
	_, e = s.AcceptVariant(ctx, a.ID, v.ID, UserAuthor("u1"), false)
	errKind(t, e, core.Conflict)
	out, e := s.AcceptVariant(ctx, a.ID, fmt.Sprintf("v%d", v.Seq), UserAuthor("u1"), true)
	if e != nil {
		t.Fatal(e)
	}
	_, b, e := s.HeadContent(ctx, out.Saved.Artifact)
	if e != nil || string(b) != "<h1>alt</h1>" {
		t.Fatal(string(b), e)
	}
}
