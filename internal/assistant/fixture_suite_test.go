package assistant

import (
	"context"
	"fmt"
	"os"
	"otto/internal/assistantrepo"
	"otto/internal/state/testfixture"
	"testing"
)

// Capture the suite's temporary authority before any individual test changes
// its environment. Only the pristine schema is shared: each original fixture
// still seeds and closes its own production-opened store, services and events.
var assistantFeatureFixtures = testfixture.NewFeatureSuite()

func TestMain(m *testing.M) {
	code := m.Run()
	if err := assistantFeatureFixtures.Close(); err != nil {
		fmt.Fprintln(os.Stderr, "close owned assistant feature template:", err)
		code = 1
	}
	os.Exit(code)
}

func TestAssistantFeatureFixturesKeepThreadsOwnersServicesAndCloseIndependent(t *testing.T) {
	first, firstRepo, firstStore, firstOwner, firstBus := threadsFixture(t)
	second, _, secondStore, secondOwner, secondBus := threadsFixture(t)
	if first == second || firstStore == secondStore || firstBus == secondBus || firstOwner == secondOwner {
		t.Fatal("mutable assistant fixture dependencies or identities shared")
	}
	ctx := context.Background()
	created, err := firstRepo.CreateThread(ctx, assistantrepo.NewThread{OwnerUserID: firstOwner, Title: "only first", Provider: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	var count int
	if err = secondStore.Reader.QueryRowContext(ctx, `SELECT count(*) FROM assistant_threads WHERE id = ?`, created.ID).Scan(&count); err != nil || count != 0 {
		t.Fatal("thread row leaked into independent assistant store", count, err)
	}
	if err = secondStore.Reader.QueryRowContext(ctx, `SELECT count(*) FROM users WHERE id = ?`, firstOwner).Scan(&count); err != nil || count != 0 {
		t.Fatal("owner leaked into independent assistant store", count, err)
	}
	if err = first.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if err = firstStore.Close(); err != nil {
		t.Fatal(err)
	}
	if err = secondStore.Reader.PingContext(ctx); err != nil {
		t.Fatal("closing first fixture closed second store", err)
	}
	_, _, thirdStore, thirdOwner, _ := threadsFixture(t)
	if thirdOwner == firstOwner || thirdOwner == secondOwner {
		t.Fatal("new clone reused another fixture's owner")
	}
	if err = thirdStore.Reader.QueryRowContext(ctx, `SELECT count(*) FROM assistant_threads`).Scan(&count); err != nil || count != 0 {
		t.Fatal("mutable thread rows contaminated pristine template", count, err)
	}
}
