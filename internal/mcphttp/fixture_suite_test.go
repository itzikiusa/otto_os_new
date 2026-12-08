package mcphttp

import (
	"context"
	"fmt"
	"os"
	"testing"

	"otto/internal/auth"
	"otto/internal/state/testfixture"
)

// Capture temporary-directory authority before any individual test can change
// TMPDIR. Only newFixture clones this pristine schema; all rows, credentials,
// secrets, transports and service cleanup remain owned by each original fixture.
var mcpFeatureFixtures = testfixture.NewFeatureSuite()

func TestMain(m *testing.M) {
	code := m.Run()
	if err := mcpFeatureFixtures.Close(); err != nil {
		fmt.Fprintln(os.Stderr, "close owned MCP HTTP feature template:", err)
		code = 1
	}
	os.Exit(code)
}

func TestMCPFeatureFixturesKeepRowsSecretsTokensAndCloseIndependent(t *testing.T) {
	t.Parallel()
	first, second := newFixture(t), newFixture(t)
	if first.store == second.store || first.secrets == second.secrets || first.handler == second.handler {
		t.Fatal("mutable fixture dependencies were shared")
	}
	created := createServer(t, first)
	if _, ok, err := first.secrets.Get("mcp-" + created.ID); err != nil || !ok {
		t.Fatal("first fixture secret missing", err)
	}
	if _, ok, err := second.secrets.Get("mcp-" + created.ID); err != nil || ok {
		t.Fatal("secret leaked into independent fixture", err)
	}
	if _, err := auth.New(second.store).Authenticate(context.Background(), first.tokens["root"]); err == nil {
		t.Fatal("first fixture token authenticated in second store")
	}
	var count int
	if err := second.store.Reader.QueryRow(`SELECT count(*) FROM mcp_servers`).Scan(&count); err != nil || count != 0 {
		t.Fatal("server row leaked into independent fixture", count, err)
	}
	if err := first.store.Close(); err != nil {
		t.Fatal(err)
	}
	if err := second.store.Reader.PingContext(context.Background()); err != nil {
		t.Fatal("closing first fixture closed second", err)
	}
	third := newFixture(t)
	if err := third.store.Reader.QueryRow(`SELECT count(*) FROM mcp_servers`).Scan(&count); err != nil || count != 0 {
		t.Fatal("mutable rows contaminated pristine template", count, err)
	}
}
