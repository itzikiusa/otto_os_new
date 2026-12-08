package sessionmanager

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"otto/internal/core"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
)

func TestActualRenameMetaArchiveUnarchiveRemovePreserveSourceStateMachine(t *testing.T) {
	t.Parallel()
	m, repo, _, ws := fixture(t)
	ctx := context.Background()
	s := shell(t, m, ws, "while IFS= read -r line; do :; done")
	renamed, e := m.UpdateTitle(ctx, s.ID, "Human title")
	if e != nil || renamed.Title != "Human title" {
		t.Fatalf("rename=%+v %v", renamed, e)
	}
	if !strings.Contains(string(renamed.Meta), `"title_source":"user"`) {
		t.Fatalf("user name ownership=%s", renamed.Meta)
	}
	_, e = m.UpdateMeta(ctx, s.ID, json.RawMessage(`{"custom":{"old":1,"keep":2}}`))
	if e != nil {
		t.Fatal(e)
	}
	changed, e := m.UpdateMeta(ctx, s.ID, json.RawMessage(`{"custom":{"new":3},"title_source":null}`))
	if e != nil {
		t.Fatal(e)
	}
	var obj map[string]json.RawMessage
	_ = json.Unmarshal(changed.Meta, &obj)
	if string(obj["custom"]) != `{"new":3}` || obj["title_source"] != nil {
		t.Fatalf("shallow atomic meta=%s", changed.Meta)
	}
	_, e = m.UpdateMeta(ctx, s.ID, json.RawMessage(`{"account_id":null}`))
	requireAuthorityError(t, e, core.Invalid, "a session keeps its original account; create a new session to choose another")
	archived, e := m.Archive(ctx, s.ID)
	if e != nil || !archived.Archived || archived.Status != sessionmodel.Exited || m.IsLive(s.ID) {
		t.Fatalf("archive=%+v %v", archived, e)
	}
	requireAuthorityError(t, m.EnsureLive(ctx, s.ID), core.Conflict, "session is archived — unarchive it first")
	reopened, e := m.Unarchive(ctx, s.ID)
	if e != nil || reopened.Archived || reopened.Status != sessionmodel.Reconnectable || m.IsLive(s.ID) {
		t.Fatalf("unarchive=%+v %v", reopened, e)
	}
	archivedFilter := false
	list, e := m.ListFiltered(ctx, []sessionsrepo.Scope{{WorkspaceID: ws.ID}}, sessionsrepo.ListFilter{Archived: &archivedFilter})
	if e != nil || len(list) != 1 || list[0].ID != s.ID {
		t.Fatalf("filter=%+v %v", list, e)
	}
	owned := filepath.Join(m.options.DataDir, "sessions", s.ID)
	if e = os.MkdirAll(owned, 0700); e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(filepath.Join(owned, "pasted-image.fixture"), []byte("private-fixture"), 0600); e != nil {
		t.Fatal(e)
	}
	if e = m.Remove(ctx, s.ID); e != nil {
		t.Fatal(e)
	}
	_, e = repo.Get(ctx, s.ID)
	var typed core.Error
	if !errors.As(e, &typed) || typed.Kind != core.NotFound {
		t.Fatalf("removed row=%v", e)
	}
	if _, e = os.Lstat(owned); !os.IsNotExist(e) {
		t.Fatalf("removed own files remain=%v", e)
	}
	if m.VerifyIngestToken(s.ID, "any") {
		t.Fatal("removed session retained ingest credential")
	}
}

func TestHumanSubmitReauthorizesBeforeEnterAndSanitizesLiteralControlBytes(t *testing.T) {
	t.Parallel()
	m, _, _, ws := fixture(t)
	ctx := context.Background()
	s := shell(t, m, ws, `stty raw -echo; printf 'ready'; cat > "$HOME/input.bin"`)
	h := m.LiveHandle(s.ID)
	eventually(t, "raw fixture never became ready", func() bool { return strings.Contains(string(h.Scrollback(100)), "ready") })
	stop := errors.New("access revoked")
	calls := 0
	e := m.HumanSubmitTextChecked(ctx, s.ID, "owner", false, "a\x1b[201~b\x00c\t\nd", func(context.Context) error { calls++; return stop })
	if !errors.Is(e, stop) || calls != 1 {
		t.Fatalf("reauthorize=%v calls=%d", e, calls)
	}
	expected := "\x1b[200~a[201~bc\t\nd\x1b[201~"
	eventually(t, "paste bytes did not reach actual child", func() bool {
		b, _ := os.ReadFile(filepath.Join(ws.RootPath, "input.bin"))
		return string(b) == expected
	})
	// Successful reauthorization supplies exactly one delayed Enter.
	if e = m.HumanSubmitTextChecked(ctx, s.ID, "owner", false, "next", func(context.Context) error { return nil }); e != nil {
		t.Fatal(e)
	}
	eventually(t, "confirmed submit omitted Enter", func() bool {
		b, _ := os.ReadFile(filepath.Join(ws.RootPath, "input.bin"))
		return string(b) == expected+"\x1b[200~next\x1b[201~\r"
	})
}

func TestScreenCaptureNeverResumesOfflineAndClipsUnicodeRowsFromBottom(t *testing.T) {
	t.Parallel()
	m, _, _, ws := fixture(t)
	s := shell(t, m, ws, "printf 'visible-screen\\n'; while IFS= read -r line; do :; done")
	eventually(t, "screen missing actual output", func() bool {
		screen := m.CaptureScreen(s.ID)
		return screen.Live && strings.Contains(strings.Join(screen.Lines, "\n"), "visible-screen")
	})
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if e := m.KillSession(ctx, s.ID); e != nil {
		t.Fatal(e)
	}
	offline := m.CaptureScreen(s.ID)
	if offline.Live || offline.Cols != 0 || offline.Rows != 0 || len(offline.Lines) != 0 || m.IsLive(s.ID) {
		t.Fatalf("offline capture spawned or retained a screen: %+v", offline)
	}
	rows := []string{}
	for range 80 {
		rows = append(rows, strings.Repeat("界", 250))
	}
	rows = append(rows, "", "")
	clipped := clipScreenLines(rows)
	if len(clipped) != 60 || len([]rune(clipped[0])) != 240 {
		t.Fatalf("clipped rows=%d width=%d", len(clipped), len([]rune(clipped[0])))
	}
}
