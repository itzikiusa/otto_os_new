//go:build darwin || linux

package daemon

import (
	"context"
	"encoding/json"
	"os"
	"reflect"
	"testing"
	"time"

	"otto/internal/k8s"
	"otto/internal/spa"
)

func beginMountedK8sProjectionAttempt(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, time.Second)
}

func TestK8sProjectionStockDeadline(t *testing.T) {
	before := time.Now()
	attempt, cancel := beginK8sProjectionAttempt(t.Context())
	defer cancel()
	deadline, ok := attempt.Deadline()
	if !ok || deadline.Before(before.Add(200*time.Millisecond)) || deadline.After(time.Now().Add(200*time.Millisecond)) {
		t.Fatalf("Kubernetes worker deadline = %v, want stock 200 ms", deadline)
	}

	parent, stopParent := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer stopParent()
	child, stopChild := beginK8sProjectionAttempt(parent)
	defer stopChild()
	want, _ := parent.Deadline()
	got, _ := child.Deadline()
	if !got.Equal(want) {
		t.Fatalf("Kubernetes worker deadline %v did not inherit earlier request deadline %v", got, want)
	}
}

func TestInstalledK8sProjectionStockDeadlineUsesExactWorker(t *testing.T) {
	root, wantSHA := os.Getenv("OTTO_K8S_MONITOR_TEST_ACTIVE"), os.Getenv("OTTO_K8S_MONITOR_TEST_SHA256")
	if root == "" || wantSHA == "" {
		t.Skip("set both installed Kubernetes monitor candidate pins")
	}
	packages := spa.NewFirstPartyPluginUI(root)
	selected, ok := packages.ResolveActive("kubernetes")
	if !ok || selected.Worker.SHA256 != wantSHA {
		t.Fatal("installed Kubernetes worker did not match the supplied pin")
	}
	directory := t.TempDir()
	t.Run("events", func(t *testing.T) {
		prepare := selectedK8sMonitorEventProjector(packages, directory, beginK8sProjectionAttempt)
		project := prepare(t.Context())
		if project == nil {
			t.Fatal("production monitor event admission declined the pinned package")
		}
		projected, supported := project(t.Context(), []string{`{"exit_code":137,"until":18446744073709551615}`, ""}, true)
		got, err := json.Marshal(projected)
		const want = `[{"exit_code":137,"until":18446744073709551615},null]`
		if !supported || err != nil || string(got) != want {
			t.Fatalf("installed event projection declined or returned different data under stock 200 ms: %s, %v", got, err)
		}
	})
	t.Run("contexts", func(t *testing.T) {
		project := selectedK8sDiscoveryProjector(packages, directory, beginK8sProjectionAttempt)
		projected, accepted := project(t.Context(), k8s.DiscoveryFacts{
			Current: "fixture-context", ClusterNames: []string{"fixture-cluster"},
			Contexts: []k8s.DiscoveryContextKey{{Name: "fixture-context", Cluster: "fixture-cluster"}},
		})
		want := []k8s.DiscoveryLink{{Current: true, ServerIndex: 0}}
		if !accepted || !reflect.DeepEqual(projected, want) {
			t.Fatalf("installed context projection declined or returned different data under stock 200 ms: %+v", projected)
		}
	})
}
