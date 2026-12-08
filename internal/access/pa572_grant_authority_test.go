package access

import (
	"testing"

	"otto/internal/auth"
)

func TestPA572RequestCredentialControlsImplicitFeatureAndPluginGrants(t *testing.T) {
	store, ctx := fixture(t)
	root := user("root")
	withheld := auth.WithRequestCredential(ctx, auth.RequestCredential{Agent: true, RootWithheld: true})
	if auth.RootAuthority(withheld, root) {
		t.Fatal("request's privileged root authority was restored")
	}

	for _, cached := range []bool{false, true} {
		repo := NewGrantsRepo(store)
		if cached {
			repo = repo.WithCache(NewGrantCache())
		}
		if got, err := repo.CapabilityOf(withheld, root, Git); got != Admin || err != nil {
			t.Fatalf("root's shared Git visibility changed: capability %v, error %v", got, err)
		}
		if err := repo.CheckGlobal(withheld, root, ScheduledTasks, Edit, "requires scheduled_tasks:edit"); err != nil {
			t.Fatalf("root's ordinary Rooms feature admission changed: %v", err)
		}
		if got, err := repo.CapabilityOfPlugin(withheld, root, "fixture-plugin"); got != Admin || err != nil {
			t.Fatalf("root's shared plugin capability changed: capability %v, error %v", got, err)
		}
	}
}
