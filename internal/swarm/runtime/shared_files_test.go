package runtime

import (
	"context"
	"encoding/json"
	"otto/internal/events"
	"otto/internal/swarmrepo"
	"strings"
	"testing"
)

func TestSourceSharedFileWarningsDedupeAndGenerationCleanup(t *testing.T) {
	state := NewSharedFiles()
	if got := state.Record("s", "a", "First", []string{"z.rs", "a.rs"}); len(got) != 0 {
		t.Fatal(got)
	}
	warnings := state.Record("s", "b", "Second", []string{"z.rs", "a.rs", "a.rs"})
	if len(warnings) != 1 || strings.Join(warnings[0].Files, ",") != "a.rs,z.rs" || !strings.Contains(warnings[0].Body, "Second and First both modified 2 shared file(s): `a.rs`, `z.rs`") {
		t.Fatal(warnings)
	}
	if got := state.Record("s", "b", "Second", []string{"a.rs", "z.rs"}); len(got) != 0 {
		t.Fatal("duplicate announcement", got)
	}
	state.ForgetBranch("s", "a")
	if got := state.Record("s", "a", "First", []string{"a.rs", "z.rs"}); len(got) != 1 {
		t.Fatal("forgotten overlap suppressed", got)
	}
	state.ForgetBranch("s", "a")
	state.ForgetBranch("s", "b")
	if state.TrackedSwarms() != 0 {
		t.Fatal("last branch leaked swarm map")
	}
	state.ForgetBranch("absent", "missing")
	if state.TrackedSwarms() != 0 {
		t.Fatal("forget allocated")
	}
}
func TestActualSystemBoardPublicationAndMissingRepoMergeError(t *testing.T) {
	o, _ := hostFixture(t)
	h, e := NewHost(context.Background(), o)
	if e != nil {
		t.Fatal(e)
	}
	defer h.Close()
	ctx := context.Background()
	row, e := o.Repository.CreateSwarm(ctx, swarmrepo.NewSwarm{WorkspaceID: "w", Name: "private", CreatedBy: "u"})
	if e != nil {
		t.Fatal(e)
	}
	sub := o.Events.Subscribe()
	defer sub.Close()
	h.SystemPostMeta(ctx, row.ID, nil, nil, "shared", "private shared files", json.RawMessage(`{"event":"shared_files","files":["x.go"]}`))
	board, e := o.Repository.ListBoard(ctx, row.ID, nil, nil, 300)
	if e != nil || len(board) != 1 || board[0].AuthorAgentID != nil || board[0].AuthorUserID != nil {
		t.Fatal(board, e)
	}
	event, e := sub.TryRecv()
	if e != nil {
		t.Fatal(e)
	}
	posted, ok := event.(events.SwarmMessagePosted)
	if !ok || posted.SwarmID != row.ID {
		t.Fatal(event)
	}
	result := h.MergeTaskBranch(ctx, row, swarmrepo.SwarmProject{ID: "p"}, "privatebranch")
	if result.Status != "error" || result.Note == nil || !strings.Contains(*result.Note, "integration worktree: invalid: project has no repo_path") {
		t.Fatal(result)
	}
}
