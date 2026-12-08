package k8s

import (
	"context"
	"encoding/json"
	"os"
	"otto/internal/core"
	"otto/internal/pty"
	"otto/internal/sessionmodel"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type spawnerFunc func(context.Context, string, string, string, pty.CommandSpec, string, json.RawMessage) (sessionmodel.Session, error)

func (f spawnerFunc) SpawnCommand(ctx context.Context, ws, user, provider string, spec pty.CommandSpec, title string, meta json.RawMessage) (sessionmodel.Session, error) {
	return f(ctx, ws, user, provider, spec, title, meta)
}
func TestKubernetesSessionLaunchDelegatesExactMetadataAndOriginalK9sConfig(t *testing.T) {
	ctx := context.Background()
	cliCalls, spawns := 0, 0
	service, root, _ := clusterServiceFixture(t, executorFunc(func(_ context.Context, inv Invocation) (CLIOutput, error) {
		cliCalls++
		return CLIOutput{Stdout: `{"users":[{"user":{"token":"static-fixture"}}]}`}, nil
	}))
	cluster, e := service.Create(ctx, root, UpsertClusterRequest{Name: "cluster", ContextName: "ctx", DefaultNamespace: ptr("shop")})
	if e != nil {
		t.Fatal(e)
	}
	service.spawner = spawnerFunc(func(_ context.Context, ws, user, provider string, spec pty.CommandSpec, title string, raw json.RawMessage) (sessionmodel.Session, error) {
		spawns++
		if ws != "workspace" || user != root.ID || provider != "k8s" || spec.CWD != nil || strings.Contains(strings.Join(spec.Args, " "), "--request-timeout") {
			t.Fatal(ws, user, provider, spec)
		}
		var meta map[string]any
		if e := json.Unmarshal(raw, &meta); e != nil {
			t.Fatal(e)
		}
		k := meta["k8s"].(map[string]any)
		if k["cluster_id"] != cluster.ID || k["cluster_name"] != cluster.Name {
			t.Fatal(meta)
		}
		switch spawns {
		case 1:
			if title != "pod · shop" || k["ns"] != "shop" || k["pod"] != "pod" || k["mode"] != "exec" {
				t.Fatal(title, meta)
			}
			if value, ok := k["container"]; !ok || value != nil {
				t.Fatal("source explicit null container missing", meta)
			}
		case 2:
			if title != "k9s · cluster" || k["ns"] != nil || k["mode"] != "k9s" {
				t.Fatal(title, meta)
			}
			assertStep(t, spec.Args, []string{"--context", "ctx", "-n", "shop"})
		}
		return sessionmodel.Session{ID: "private-test-delegated-session"}, nil
	})
	got, e := service.Exec(ctx, root, cluster, ExecRequest{WorkspaceID: "workspace", NS: " shop ", Pod: " pod ", Container: ptr(" ")})
	if e != nil || got.ID != "private-test-delegated-session" || spawns != 1 {
		t.Fatal(got, e, spawns)
	}
	_, e = service.Exec(ctx, root, cluster, ExecRequest{WorkspaceID: "workspace", NS: "shop", Pod: "--context=other"})
	errorKind(t, e, core.Invalid)
	if spawns != 1 {
		t.Fatal("invalid pod spawned")
	}
	_, e = service.K9s(ctx, root, cluster, K9sRequest{WorkspaceID: "workspace"})
	errorKind(t, e, core.Invalid)
	if spawns != 1 || cliCalls != 1 {
		t.Fatal("missing k9s should fail before credential derivation", spawns, cliCalls)
	}
	if e = os.MkdirAll(filepath.Join(service.dataDir, "bin"), 0700); e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(filepath.Join(service.dataDir, "bin", "k9s"), nil, 0600); e != nil {
		t.Fatal(e)
	}
	overlay := TokenOverlayPath(service.dataDir, cluster.ID)
	if e = writeTokenPrivate(overlay, []byte(`{}`)); e != nil {
		t.Fatal(e)
	}
	service.tokens.entries[cluster.ID] = tokenEntry{path: &overlay, freshUntil: time.Now().Add(time.Hour), fingerprint: service.tokens.fingerprint(cluster)}
	if _, e = service.K9s(ctx, root, cluster, K9sRequest{WorkspaceID: "workspace"}); e != nil || spawns != 2 {
		t.Fatal(e, spawns)
	}
	if cliCalls != 1 {
		t.Fatal("fresh cached overlay should skip re-derivation", cliCalls)
	}
}
