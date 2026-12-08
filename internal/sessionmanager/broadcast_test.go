package sessionmanager

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"otto/internal/activitymodel"
	"otto/internal/activityrepo"
	"otto/internal/pty"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
)

func TestBroadcastLiteralTargetsAndBestEffortRecipientsUseRealPTYAndTrail(t *testing.T) {
	t.Parallel()
	m, repo, _, ws := fixture(t)
	ctx := context.Background()
	m.options.Activity = activityrepo.New(repo.Pool())
	provider := "fixture-broadcast"
	spawn := func() sessionmodel.Session {
		t.Helper()
		row, e := m.Create(ctx, ws, "owner", CreateRequest{Kind: sessionmodel.Agent, Provider: &provider}, &pty.CommandSpec{Program: "/bin/sh", Args: []string{"-c", `stty raw -echo; printf ready; cat > "$HOME/$OTTO_SESSION_ID.bytes"`}, CWD: &ws.RootPath, Env: [][2]string{}})
		if e != nil {
			t.Fatal(e)
		}
		eventually(t, "raw fixture not ready", func() bool { return slices.Contains(m.LiveHandle(row.ID).ScreenRows(), "ready") })
		return row
	}
	a, b := spawn(), spawn()
	connection := shell(t, m, ws, "while IFS= read -r line; do :; done")
	// Source queries eligible persisted rows, then skips each real transport
	// failure independently; no pretend send to a running row without a process.
	offline, e := repo.Create(ctx, sessionsrepo.NewSession{WorkspaceID: ws.ID, Kind: sessionmodel.Agent, Provider: provider, Title: "offline", CWD: ws.RootPath, CreatedBy: "owner", Meta: []byte(`{}`)})
	if e != nil {
		t.Fatal(e)
	}
	text := "literal ESC \x1b[201~ payload"
	hit, e := m.BroadcastMessage(ctx, ws.ID, text, []string{a.ID, connection.ID, offline.ID})
	if e != nil || !slices.Equal(hit, []string{a.ID}) {
		t.Fatalf("targeted recipients=%#v %v", hit, e)
	}
	bytesFor := func(id string) string {
		value, _ := os.ReadFile(filepath.Join(m.options.Home, id+".bytes"))
		return string(value)
	}
	expected := "\x1b[200~literal ESC [201~ payload\x1b[201~\r"
	eventually(t, "target did not receive exact source paste+Enter", func() bool { return bytesFor(a.ID) == expected })
	if got := bytesFor(b.ID); got != "" {
		t.Fatalf("untargeted recipient received %q", got)
	}
	empty, e := m.BroadcastMessage(ctx, ws.ID, "do not send", []string{})
	if e != nil || len(empty) != 0 {
		t.Fatalf("empty targets=%#v %v", empty, e)
	}
	hit, e = m.BroadcastMessage(ctx, ws.ID, "all", nil)
	if e != nil || len(hit) != 2 || !slices.Contains(hit, a.ID) || !slices.Contains(hit, b.ID) {
		t.Fatalf("all recipients=%#v %v", hit, e)
	}
	eventually(t, "broadcast did not persist source user attribution", func() bool {
		rows, e := m.options.Activity.ListTrail(ctx, b.ID, -1)
		if e != nil {
			return false
		}
		for _, row := range rows {
			if row.Source == activitymodel.TrailSourceUser && row.Summary == "all" {
				return true
			}
		}
		return false
	})
	rows, e := m.options.Activity.ListTrail(ctx, offline.ID, -1)
	if e != nil || len(rows) != 0 {
		t.Fatalf("failed recipient recorded successful message: %#v %v", rows, e)
	}
}

func TestPruneActivityTrailMatchesSourceOptionalAndBestEffortFailure(t *testing.T) {
	m, repo, _, _ := fixture(t)
	if n := m.PruneActivityTrail(context.Background(), 1, nil); n != 0 {
		t.Fatalf("absent store pruned %d", n)
	}
	m.options.Activity = activityrepo.New(repo.Pool())
	if e := repo.Pool().Close(); e != nil {
		t.Fatal(e)
	}
	if n := m.PruneActivityTrail(context.Background(), 1, nil); n != 0 {
		t.Fatalf("failed source prune returned %d", n)
	}
}
