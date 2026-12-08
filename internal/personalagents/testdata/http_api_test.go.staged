package personalagents

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestHTTPDependencyBindingAndWorkspaceDelegate(t *testing.T) {
	engine, _, store, agent, _ := engineFixture(t)
	if !engine.DependenciesMatch(store, engine.o.Manager, engine.o.Policy, engine.o.Events) || engine.DependenciesMatch(nil, engine.o.Manager, engine.o.Policy, engine.o.Events) || engine.DependenciesMatch(store, nil, engine.o.Policy, engine.o.Events) {
		t.Fatal("identity binding")
	}
	expected, e := engine.AgentDirectory(agent)
	if e != nil {
		t.Fatal(e)
	}
	actual, e := engine.EnsureWorkspace(context.Background(), agent)
	if e != nil || actual != expected {
		t.Fatal(actual, expected, e)
	}
	if info, e := os.Stat(filepath.Join(actual, "memory", "notes.md")); e != nil || !info.Mode().IsRegular() {
		t.Fatal("real source provision", info, e)
	}
}
