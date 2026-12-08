package vault

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSourceOKFValidationOptionalMetadataAndGeneratedIndexes(t *testing.T) {
	eng, root := engineFixture(t)
	ctx := context.Background()
	v, e := eng.Register(ctx, "w", "Bundle", &root, true)
	if e != nil {
		t.Fatal(e)
	}
	if e = eng.Scan(ctx, v.ID); e != nil {
		t.Fatal(e)
	}
	rep, e := eng.OKFValidate(ctx, "w", v.ID)
	if e != nil || !rep.Conformant {
		t.Fatal(rep, e)
	}
	for path, body := range map[string]string{"services/raw.md": "no frontmatter", "services/untyped.md": "---\ntitle: X\n---\nbody", "services/index.md": "---\ntype: invalid\n---\n# Services", "log.md": "# Log\n\n## July 10th\n* Update", "services/current.md": "---\ntype: Attested Computation\ntitle: Current\ndescription: A computation definition.\ngenerated: {by: process:test, at: '2026-09-20T00:00:00Z'}\nverified: {by: human:reviewer, at: '2026-09-20T01:00:00Z'}\nsources: [{resource: /services/auth-api.md}]\nstatus: stable\nstale_after: '2030-01-01T00:00:00Z'\n---\n# Definition", "services/malformed.md": "---\ntype: Future Type\ntitle: Optional\ndescription: Consumable.\ngenerated: {at: yesterday}\nverified: true\nsources: [42]\nstatus: unexpected\nstale_after: 3 days\n---\nContent"} {
		if _, e = eng.WriteNote(ctx, "w", v.ID, path, body, nil); e != nil {
			t.Fatal(e)
		}
	}
	rep, e = eng.OKFValidate(ctx, "w", v.ID)
	if e != nil || rep.Conformant {
		t.Fatal(rep, e)
	}
	seen := map[string]bool{}
	for _, f := range append(rep.Errors, rep.Warnings...) {
		seen[f.Rule] = true
		if f.Path == "services/current.md" {
			t.Fatal("valid v0.2 metadata warned", f)
		}
	}
	for _, rule := range []string{"E1", "E2", "E3", "W5", "W6"} {
		if !seen[rule] {
			t.Fatal("missing rule", rule, rep)
		}
	}
	if e = os.Remove(filepath.Join(root, "services/index.md")); e != nil {
		t.Fatal(e)
	}
	if e = eng.Scan(ctx, v.ID); e != nil {
		t.Fatal(e)
	}
	for _, version := range []string{"0.1", "0.2", "0.3"} {
		if _, e = eng.WriteNote(ctx, "w", v.ID, "index.md", "---\nokf_version: \""+version+"\"\n---\n# Old", nil); e != nil {
			t.Fatal(e)
		}
		n, e := eng.OKFIndexes(ctx, "w", v.ID)
		if e != nil || n < 3 {
			t.Fatal(n, e)
		}
		raw, e := os.ReadFile(filepath.Join(root, "index.md"))
		if e != nil || !strings.Contains(string(raw), "okf_version: \""+version+"\"") || !strings.Contains(string(raw), "[services](services/index.md)") {
			t.Fatal(string(raw), e)
		}
	}
	path := "index.md"
	revs, e := eng.Revisions(ctx, "w", v.ID, &path)
	if e != nil || len(revs) < 3 {
		t.Fatal("generated index bypassed history", revs, e)
	}
}
func TestSourceGeneratedIndexSnapshotHashRejectsConcurrentEdit(t *testing.T) {
	eng, root := engineFixture(t)
	ctx := context.Background()
	v, e := eng.Register(ctx, "w", "CAS", &root, true)
	if e != nil {
		t.Fatal(e)
	}
	if e = eng.Scan(ctx, v.ID); e != nil {
		t.Fatal(e)
	}
	started, resume := make(chan struct{}), make(chan struct{})
	eng.mu.Lock()
	eng.okfHook = func() { close(started); <-resume }
	eng.mu.Unlock()
	answer := make(chan error, 1)
	go func() { _, e := eng.OKFIndexes(ctx, "w", v.ID); answer <- e }()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("snapshot not reached")
	}
	if _, e = eng.WriteNote(ctx, "w", v.ID, "index.md", "# Human edit", nil); e != nil {
		t.Fatal(e)
	}
	close(resume)
	select {
	case e = <-answer:
		if e == nil || !strings.Contains(e.Error(), "changed on disk") {
			t.Fatal(e)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("generator stuck")
	}
	raw, e := os.ReadFile(filepath.Join(root, "index.md"))
	if e != nil || string(raw) != "# Human edit" {
		t.Fatal(string(raw), e)
	}
}
