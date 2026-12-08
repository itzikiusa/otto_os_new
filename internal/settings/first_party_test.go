package settings

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"otto/internal/core"
)

func TestSelectInstalledFirstPartyExactSemantics(t *testing.T) {
	repo, _ := fixture(t)
	ctx := context.Background()

	// 1. Unknown slug is rejected before touching SQLite.
	if _, err := repo.SelectInstalledFirstParty(ctx, "not-a-plugin"); err == nil {
		t.Fatal("expected invalid error for unknown slug")
	} else {
		var ce core.Error
		if !errors.As(err, &ce) || ce.Kind != core.Invalid {
			t.Fatalf("expected core.Invalid error, got %v", err)
		}
	}

	// 2. Missing row returns (false, nil) and creates nothing.
	selected, err := repo.SelectInstalledFirstParty(ctx, "git")
	if err != nil || selected {
		t.Fatalf("missing row: got selected=%v err=%v", selected, err)
	}
	if existing, getErr := repo.Get(ctx, FirstPartyDistributionKey); getErr != nil || existing != nil {
		t.Fatalf("missing row must stay absent: raw=%s err=%v", existing, getErr)
	}

	// 3. Pending (seed_complete=false) row is left untouched and returns (false, nil).
	pendingJSON := raw(`{"profile_existed":false,"seed_complete":false,"choices":{"agents":true,"threads":true,"git":false},"default_route":"threads","failed_manifest":null}`)
	if err := repo.Put(ctx, FirstPartyDistributionKey, pendingJSON); err != nil {
		t.Fatal(err)
	}
	selected, err = repo.SelectInstalledFirstParty(ctx, "git")
	if err != nil || selected {
		t.Fatalf("pending row: got selected=%v err=%v", selected, err)
	}
	afterPending, err := repo.Get(ctx, FirstPartyDistributionKey)
	if err != nil || string(afterPending) != string(pendingJSON) {
		t.Fatalf("pending row was modified: %s", afterPending)
	}

	// 4. Completed Basic row: selecting git + hyphenated personal-agents updates
	//    only those two keys while preserving vault=false and default_route.
	completedJSON := raw(`{"profile_existed":false,"seed_complete":true,"choices":{"agents":true,"threads":true,"git":false,"personal-agents":false,"vault":false},"default_route":"threads","failed_manifest":null}`)
	if err := repo.Put(ctx, FirstPartyDistributionKey, completedJSON); err != nil {
		t.Fatal(err)
	}
	for _, slug := range []string{"git", "personal-agents"} {
		selected, err = repo.SelectInstalledFirstParty(ctx, slug)
		if err != nil || !selected {
			t.Fatalf("selecting %s failed: selected=%v err=%v", slug, selected, err)
		}
	}
	updatedRaw, err := repo.Get(ctx, FirstPartyDistributionKey)
	if err != nil {
		t.Fatal(err)
	}
	var decoded struct {
		ProfileExisted bool            `json:"profile_existed"`
		SeedComplete   bool            `json:"seed_complete"`
		Choices        map[string]bool `json:"choices"`
		DefaultRoute   string          `json:"default_route"`
		FailedManifest *string         `json:"failed_manifest"`
	}
	if err := json.Unmarshal(updatedRaw, &decoded); err != nil {
		t.Fatalf("unmarshal updated row: %v", err)
	}
	if decoded.ProfileExisted || !decoded.SeedComplete || decoded.DefaultRoute != "threads" || decoded.FailedManifest != nil {
		t.Fatalf("top-level metadata drifted: %+v", decoded)
	}
	if !decoded.Choices["agents"] || !decoded.Choices["threads"] || !decoded.Choices["git"] || !decoded.Choices["personal-agents"] || decoded.Choices["vault"] {
		t.Fatalf("choices drifted: %+v", decoded.Choices)
	}

	// 5. Re-selecting an already-enabled slug returns (true, nil) and keeps values identical.
	selected, err = repo.SelectInstalledFirstParty(ctx, "git")
	if err != nil || !selected {
		t.Fatalf("replay select git: selected=%v err=%v", selected, err)
	}
	replayedRaw, err := repo.Get(ctx, FirstPartyDistributionKey)
	if err != nil || string(replayedRaw) != string(updatedRaw) {
		t.Fatalf("replay mutated row: before=%s after=%s err=%v", updatedRaw, replayedRaw, err)
	}
}
