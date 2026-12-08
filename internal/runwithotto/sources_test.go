//go:build !otto_git_plugin_only

package runwithotto

import (
	"context"
	"os"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/findingsrepo"
	"otto/internal/gitservice"
	"otto/internal/identity"
	"path/filepath"
	"strings"
	"testing"
)

func TestSourceRepoSelectionAndExplicitCrossWorkspaceEditorPolicy(t *testing.T) {
	src, s := sourceFixture(t)
	ctx := context.Background()
	db := s.o.Store
	first, e := s.gitStore.CreateRepo(ctx, gitservice.NewRepo{WorkspaceID: "ws", Name: "first", Path: t.TempDir()})
	if e != nil {
		t.Fatal(e)
	}
	got, e := src.ResolveRepo(ctx, "ws", "unknown", nil, SourceChannel, "")
	if e != nil || got.ID != first.ID {
		t.Fatal(got, e)
	}
	if _, e = db.Writer.Exec(`INSERT INTO workspaces(id,name,root_path,created_at) VALUES('foreign','other','/other','2026-10-01T00:00:00Z')`); e != nil {
		t.Fatal(e)
	}
	foreign, e := s.gitStore.CreateRepo(ctx, gitservice.NewRepo{WorkspaceID: "foreign", Name: "foreign", Path: t.TempDir()})
	if e != nil {
		t.Fatal(e)
	}
	_, e = src.ResolveRepo(ctx, "ws", "unknown", &foreign.ID, SourceChannel, "")
	sourceProblem(t, e, core.NotFound)
	user, e := identity.New(db).Create(ctx, "member", "", "Member", false)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = db.Writer.Exec(`INSERT INTO workspace_members(workspace_id,user_id,role) VALUES('foreign',?,'viewer')`, user.ID); e != nil {
		t.Fatal(e)
	}
	_, e = src.ResolveRepo(ctx, "ws", user.ID, &foreign.ID, SourceChannel, "")
	sourceProblem(t, e, core.NotFound)
	if _, e = db.Writer.Exec(`UPDATE workspace_members SET role=? WHERE user_id=?`, auth.Editor, user.ID); e != nil {
		t.Fatal(e)
	}
	got, e = src.ResolveRepo(ctx, "ws", user.ID, &foreign.ID, SourceChannel, "")
	if e != nil || got.ID != foreign.ID {
		t.Fatal(got, e)
	}
}
func TestSourceLocalFindingChannelStoryTestAndReportContent(t *testing.T) {
	src, s := sourceFixture(t)
	ctx := context.Background()
	db := s.o.Store
	if _, e := db.Writer.Exec(`INSERT INTO repos(id,workspace_id,name,path,created_at) VALUES('repo','ws','fixture','/owned','2026-10-01T00:00:00Z');INSERT INTO pr_reviews(id,repo_id,pr_number,created_at) VALUES('review','repo',0,'2026-10-01T00:00:00Z');INSERT INTO scheduled_tasks(id,workspace_id,name,created_at,updated_at) VALUES('task','ws','fixture','2026-10-01T00:00:00Z','2026-10-01T00:00:00Z')`); e != nil {
		t.Fatal(e)
	}
	fix, path := "Use the correct value", "src/app.go"
	f, _, e := findingsrepo.New(db).Upsert(ctx, findingsrepo.NewFinding{WorkspaceID: "ws", RepoID: "repo", ReviewID: "review", Severity: "blocker", Title: "Bad value", Body: "Details", Evidence: "Evidence", SuggestedFix: &fix, Path: &path, Reviewer: "fixture", Fingerprint: "unique"})
	if e != nil {
		t.Fatal(e)
	}
	run := Run{WorkspaceID: "ws", SourceKind: SourceFinding, SourceRef: f.ID}
	resolved, e := src.Resolve(ctx, run, gitservice.Repo{})
	if e != nil || resolved.Title != "Bad value" || resolved.Goal != "Fix the review finding: Bad value" || !strings.Contains(resolved.BodyMD, "## Suggested fix\nUse the correct value") || !strings.Contains(resolved.BodyMD, "Location: src/app.go") {
		t.Fatal(resolved, e)
	}
	run.WorkspaceID = "other"
	_, e = src.Resolve(ctx, run, gitservice.Repo{})
	sourceProblem(t, e, core.NotFound)
	seed := strings.Repeat("😀", 3100)
	run = Run{WorkspaceID: "ws", SourceKind: SourceChannel, Title: "Channel", Goal: "Handle it", ContextSummary: &seed}
	resolved, e = src.Resolve(ctx, run, gitservice.Repo{})
	if e != nil || len(resolved.BodyMD) != 12000+len("\n…(truncated)") || resolved.Goal != "Handle it" {
		t.Fatal(resolved, e)
	}
	_, e = db.Writer.Exec(`INSERT INTO product_stories(id,workspace_id,source_kind,account_id,source_key,title,url,stage,tags,created_by,created_at,updated_at) VALUES('story','ws','jira','account','PROJ-1','Story title','https://example.invalid/story','analyzed','tag','root','2026-10-01T00:00:00Z','2026-10-01T00:00:00Z');INSERT INTO product_testcase_runs(id,story_id,status,created_by,created_at) VALUES('tc-run','story','draft','root','2026-10-01T00:00:00Z');INSERT INTO product_testcases(id,run_id,story_id,title,category,steps_json,status,created_at,updated_at) VALUES('case','tc-run','story','Fails','edge','{}','FAILED','2026-10-01T00:00:00Z','2026-10-01T00:00:00Z'),('passing','tc-run','story','Passes','happy','{}','approved','2026-10-01T00:00:00Z','2026-10-01T00:00:00Z')`)
	if e != nil {
		t.Fatal(e)
	}
	run = Run{WorkspaceID: "ws", SourceKind: SourceProductStory, SourceRef: "story"}
	resolved, e = src.Resolve(ctx, run, gitservice.Repo{})
	if e != nil || resolved.Title != "Story title" || resolved.BodyMD != "Source: PROJ-1 (https://example.invalid/story)\nStage: analyzed\nTags: tag" {
		t.Fatal(resolved, e)
	}
	run.SourceKind = SourceTest
	run.SourceRef = "tc-run"
	resolved, e = src.Resolve(ctx, run, gitservice.Repo{})
	if e != nil || resolved.Title != "Failing test cases (1)" || resolved.BodyMD != "- [FAILED] Fails (edge)" {
		t.Fatal(resolved, e)
	}
	report := filepath.Join(t.TempDir(), "report.md")
	if e = os.WriteFile(report, []byte("Actual private report"), 0600); e != nil {
		t.Fatal(e)
	}
	_, e = db.Writer.Exec(`INSERT INTO scheduled_task_runs(id,task_id,workspace_id,status,trigger,started_at,summary,report_path,created_at) VALUES('report','task','ws','succeeded','manual','2026-10-01T00:00:00Z','fallback',?,'2026-10-01T00:00:00Z')`, report)
	if e != nil {
		t.Fatal(e)
	}
	run.SourceKind = SourceScheduledReport
	run.SourceRef = "report"
	resolved, e = src.Resolve(ctx, run, gitservice.Repo{})
	if e != nil || resolved.BodyMD != "Actual private report" {
		t.Fatal(resolved, e)
	}
	if e = os.Remove(report); e != nil {
		t.Fatal(e)
	}
	resolved, e = src.Resolve(ctx, run, gitservice.Repo{})
	if e != nil || resolved.BodyMD != "fallback" {
		t.Fatal(resolved, e)
	}
	run.WorkspaceID = "other"
	_, e = src.Resolve(ctx, run, gitservice.Repo{})
	sourceProblem(t, e, core.NotFound)
}
