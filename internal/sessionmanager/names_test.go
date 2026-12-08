package sessionmanager

import (
	"context"
	"encoding/json"
	"testing"

	"otto/internal/namethemesrepo"
	"otto/internal/pty"
	"otto/internal/sessionmodel"
	"otto/internal/sessions/names"
)

func TestSourceNameThemeAllocationRecyclesArchivedAndPreservesExplicitAndConnectionTitles(t *testing.T) {
	m, repo, _, ws := fixture(t)
	ctx := context.Background()
	m.options.NameThemes = namethemesrepo.New(repo.Pool())
	theme, e := m.options.NameThemes.Create(ctx, "owner", "Private fixture", []string{"Ada"})
	if e != nil {
		t.Fatal(e)
	}
	if e = m.options.NameThemes.SetActive(ctx, "owner", theme.ID); e != nil {
		t.Fatal(e)
	}
	provider := "fixture-named"
	spec := pty.CommandSpec{Program: "/bin/sh", Args: []string{"-c", "while IFS= read -r line; do :; done"}, CWD: &ws.RootPath, Env: [][2]string{}}
	create := func(title *string, kind sessionmodel.Kind) sessionmodel.Session {
		t.Helper()
		s, e := m.Create(ctx, ws, "owner", CreateRequest{Kind: kind, Provider: &provider, Title: title, Meta: json.RawMessage(`{"name_handle":"client","name_full":"client"}`)}, &spec)
		if e != nil {
			t.Fatal(e)
		}
		return s
	}
	first := create(nil, sessionmodel.Agent)
	second := create(nil, sessionmodel.Agent)
	if first.Title != "Ada" || second.Title != "Ada #2" {
		t.Fatalf("open title collision: %q / %q", first.Title, second.Title)
	}
	obj := metadata(second.Meta)
	if stringField(obj, "title_source") != "theme" || stringField(obj, "name_handle") != "Ada" || stringField(obj, "name_full") != "Ada #2" {
		t.Fatalf("allocated identity=%s", second.Meta)
	}
	if _, e = m.Archive(ctx, first.ID); e != nil {
		t.Fatal(e)
	}
	recycled := create(nil, sessionmodel.Agent)
	if recycled.Title != "Ada" {
		t.Fatalf("archived title not recycled: %q", recycled.Title)
	}
	explicit := "Keep user title"
	manual := create(&explicit, sessionmodel.Agent)
	if manual.Title != explicit || stringField(metadata(manual.Meta), "title_source") != "user" {
		t.Fatalf("explicit title=%#v", manual)
	}
	connection := create(nil, sessionmodel.Connection)
	if connection.Title == "Ada" || stringField(metadata(connection.Meta), "title_source") != "auto" {
		t.Fatalf("connection was themed: %#v", connection)
	}
	if e = m.options.NameThemes.SetActive(ctx, "owner", names.ThemeNone); e != nil {
		t.Fatal(e)
	}
	plain := create(nil, sessionmodel.Agent)
	if plain.Title == "Ada" || stringField(metadata(plain.Meta), "title_source") != "auto" {
		t.Fatalf("none sentinel ignored: %#v", plain)
	}
}

func TestSourceNameThemeMissingDefaultsAndTitlesReadFailure(t *testing.T) {
	m, repo, _, ws := fixture(t)
	ctx := context.Background()
	if got := m.allocateSessionName(ctx, ws.ID, "owner"); got != nil {
		t.Fatal("absent theme store invented allocation")
	}
	m.options.NameThemes = namethemesrepo.New(repo.Pool())
	for _, active := range []string{"", "deleted-custom-fixture"} {
		if active != "" {
			if e := m.options.NameThemes.SetActive(ctx, "owner", active); e != nil {
				t.Fatal(e)
			}
		}
		got := m.allocateSessionName(ctx, ws.ID, "owner")
		if got == nil || got.Title == "" || got.Handle == "" || got.Full == "" {
			t.Fatalf("missing/default theme did not fall back: %#v", got)
		}
	}
	// Source active() errors fall back to builtin, but unreadable open titles
	// abort allocation. Both use the actual store, not a successful callback.
	if e := repo.Pool().Reader.Close(); e != nil {
		t.Fatal(e)
	}
	if got := m.allocateSessionName(ctx, ws.ID, "owner"); got != nil {
		t.Fatalf("unreadable used titles allocated %#v", got)
	}
}
