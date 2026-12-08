package sessionmanager

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"otto/internal/chronotime"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
)

func TestSourceSuspensionStampUsesChronoOffsetPrecisionAndUnicodeEllipsis(t *testing.T) {
	m, repo, _, ws := fixture(t)
	ctx := context.Background()
	row, e := repo.Create(ctx, sessionsrepo.NewSession{WorkspaceID: ws.ID, Kind: sessionmodel.Agent, Provider: "fixture", Title: "private stamp", CWD: ws.RootPath, CreatedBy: "owner", Meta: json.RawMessage(`{}`)})
	if e != nil {
		t.Fatal(e)
	}
	m.stampSuspended(ctx, row, "respawn_failed", errors.New(strings.Repeat("界", 305)))
	updated, e := repo.Get(ctx, row.ID)
	if e != nil {
		t.Fatal(e)
	}
	var stamp struct{ Reason, At, Error string }
	if e = json.Unmarshal(metadata(updated.Meta)["suspended"], &stamp); e != nil {
		t.Fatal(e)
	}
	if !strings.HasSuffix(stamp.At, "+00:00") {
		t.Errorf("source Chrono timestamp replaced by Go timestamp: %q", stamp.At)
	}
	if parsed, e := chronotime.ParseRFC3339(stamp.At); e != nil || parsed.RFC3339() != stamp.At {
		t.Errorf("source AutoSi precision lost: %q %v", stamp.At, e)
	}
	if stamp.Error != strings.Repeat("界", 300)+"…" {
		t.Errorf("source clipped cause missing Unicode ellipsis: chars=%d suffix=%q", len([]rune(stamp.Error)), string([]rune(stamp.Error)[max(0, len([]rune(stamp.Error))-1):]))
	}
	m.stampSuspended(ctx, row, "", nil)
	updated, e = repo.Get(ctx, row.ID)
	if e != nil {
		t.Fatal(e)
	}
	if _, present := metadata(updated.Meta)["suspended"]; present {
		t.Fatalf("source null patch failed to clear suspension: %s", updated.Meta)
	}
}

func TestSourceRestoreStampUsesChronoRFC3339(t *testing.T) {
	m, repo, _, ws := fixture(t)
	ctx := context.Background()
	row, e := repo.Create(ctx, sessionsrepo.NewSession{WorkspaceID: ws.ID, Kind: sessionmodel.Agent, Provider: "fixture", Title: "private restore", CWD: ws.RootPath, CreatedBy: "owner", Meta: json.RawMessage(`{}`)})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = m.RestoreAll(ctx); e != nil {
		t.Fatal(e)
	}
	updated, e := repo.Get(ctx, row.ID)
	if e != nil {
		t.Fatal(e)
	}
	var stamp struct{ Reason, At string }
	if e = json.Unmarshal(metadata(updated.Meta)["suspended"], &stamp); e != nil {
		t.Fatal(e)
	}
	if stamp.Reason != "restart" || !strings.HasSuffix(stamp.At, "+00:00") {
		t.Fatalf("restore stamp differs from source: %#v", stamp)
	}
}
