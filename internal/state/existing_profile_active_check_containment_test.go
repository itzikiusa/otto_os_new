//go:build darwin || linux

package state_test

import (
	"crypto/sha256"
	"database/sql"
	"errors"
	"net/url"
	"os"
	"otto/internal/state"
	"otto/internal/workflows"
	"path/filepath"
	"reflect"
	"syscall"
	"testing"
)

func TestExistingSelectedReleaseContainsActiveCheckBeforeWriter(t *testing.T) {
	checkGraph, logGraph := state.ActiveCheckReleaseFixtureGraphs(t)
	for _, tc := range []struct {
		name, pinned, live, kind string
		setup                   string
		status                  string
		version                 *int64
		onRestart               string
		called                  bool
		want                    error
	}{
		{"pinned_v1_check_with_live_v2_log", checkGraph, logGraph, "check", "", "running", int64ptr(1), "resume", true, workflows.ErrSelectedReleaseWorkflowCheck},
		{"pinned_v1_log_with_live_v2_check", logGraph, checkGraph, "log",
			`UPDATE workflow_versions SET on_restart='fail' WHERE version=1`, "running", int64ptr(1), "fail", true, nil},
		{"null_pin_uses_live_check", logGraph, checkGraph, "log",
			`UPDATE workflow_runs SET workflow_version=NULL`, "running", nil, "resume", true, workflows.ErrSelectedReleaseWorkflowCheck},
		{"null_pin_uses_live_log", logGraph, logGraph, "log",
			`UPDATE workflow_runs SET workflow_version=NULL`, "running", nil, "resume", true, nil},
		{"null_pin_live_log_with_running_check_checkpoint", checkGraph, logGraph, "check",
			`UPDATE workflow_runs SET workflow_version=NULL`, "running", nil, "resume", true, workflows.ErrSelectedReleaseWorkflowCheck},
		{"null_pin_live_log_with_settled_check_checkpoint", checkGraph, logGraph, "check",
			`UPDATE workflow_runs SET workflow_version=NULL;
			UPDATE workflow_checkpoints SET checkpoint_json=json_set(checkpoint_json,'$.status','success') WHERE node_id='goal#1.1'`,
			"running", nil, "resume", true, nil},
		{"absent_non_null_pin_does_not_use_live_log", checkGraph, logGraph, "check",
			`UPDATE workflow_runs SET workflow_version=99`, "running", int64ptr(99), "", false, state.ErrSelectedReleaseWorkflowUnresolved},
		{"pending_pinned_check", checkGraph, logGraph, "check",
			`UPDATE workflow_runs SET status='pending'`, "pending", int64ptr(1), "resume", true, workflows.ErrSelectedReleaseWorkflowCheck},
		{"settled_check_is_outside_guard", checkGraph, logGraph, "check",
			`UPDATE workflow_runs SET status='canceled', finished_at='2026-12-06T00:01:00Z'`, "canceled", int64ptr(1), "", false, nil},
		{"malformed_active_graph_is_unresolved", logGraph, logGraph, "log",
			`UPDATE workflow_versions SET graph_json='{' WHERE version=1`, "running", int64ptr(1), "resume", true, state.ErrSelectedReleaseWorkflowUnresolved},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			path := state.NewActiveCheckReleaseFixture(t, tc.pinned, tc.live, tc.kind)
			// Match the canonical selected lock, on this disposable fixture only.
			dir, err := filepath.EvalSymlinks(filepath.Dir(path))
			if err != nil {
				t.Fatal(err)
			}
			path = filepath.Join(dir, filepath.Base(path))
			lock, err := os.OpenFile(filepath.Join(dir, "ottod.lock"), os.O_RDWR|os.O_CREATE|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0600)
			if err != nil {
				t.Fatal(err)
			}
			defer lock.Close()
			if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
				t.Fatal(err)
			}
			if tc.setup != "" {
				dsn := url.URL{Scheme: "file", Path: path, RawQuery: "mode=rw&_foreign_keys=on"}
				db, err := sql.Open("sqlite3", dsn.String())
				if err != nil {
					t.Fatal(err)
				}
				_, execErr := db.ExecContext(ctx, tc.setup)
				if err := errors.Join(execErr, db.Close()); err != nil {
					t.Fatal(err)
				}
			}
			before := activeCheckFingerprint(t, path)
			original := activeCheckReadEvidence(t, path, tc.status, tc.kind, tc.version)
			if err := state.VerifyReleaseProfile(ctx, path); err != nil {
				t.Fatalf("inert predecessor verification: %v", err)
			}
			checkActiveCheckFingerprint(t, before, activeCheckFingerprint(t, path))

			calls := 0
			store, err := state.OpenSelectedReleaseProfile(ctx, path, func(definition state.SelectedReleaseWorkflow) error {
				calls++
				if definition.RunID != "fixture-check-run" || definition.WorkspaceID != "fixture-workspace" ||
					definition.WorkflowID != "fixture-check-workflow" || definition.Status != tc.status ||
					!reflect.DeepEqual(definition.PinnedVersion, tc.version) || definition.OnRestart != tc.onRestart {
					t.Error("guard read the wrong saved run, version or restart policy")
				}
				wantGraph := tc.pinned
				if tc.version == nil {
					wantGraph = tc.live
				}
				if tc.name == "malformed_active_graph_is_unresolved" {
					wantGraph = "{"
				}
				if definition.GraphJSON != wantGraph {
					t.Error("guard read the wrong saved graph")
				}
				if len(definition.CheckpointJSON) != 3 {
					t.Error("guard did not read the three actual saved checkpoints")
				}
				switch tc.name {
				case "null_pin_uses_live_log", "null_pin_live_log_with_settled_check_checkpoint":
					checkActiveLogRecoveryDecision(t, definition, workflows.ResumeRun)
				case "null_pin_live_log_with_running_check_checkpoint":
					checkActiveLogRecoveryDecision(t, definition, workflows.FailRun)
				}
				return workflows.CheckSelectedReleaseWorkflow(definition)
			})
			if store != nil {
				defer func() {
					if store != nil {
						if err := store.Close(); err != nil {
							t.Error(err)
						}
					}
				}()
			}
			wantCalls := 0
			if tc.called {
				wantCalls = 1
			}
			if calls != wantCalls {
				t.Errorf("unexpected guard call count: %d", calls)
			}
			if tc.want != nil {
				if store != nil || !errors.Is(err, tc.want) {
					t.Fatalf("expected pre-writer refusal %v, store present=%t err=%v", tc.want, store != nil, err)
				}
				checkActiveCheckFingerprint(t, before, activeCheckFingerprint(t, path))
				if got := activeCheckReadEvidence(t, path, tc.status, tc.kind, tc.version); !reflect.DeepEqual(got, original) {
					t.Fatal("refusal changed original run/checkpoints/receipt or SQLx ledger")
				}
				return
			}
			if err != nil || !store.IsExistingRelease() {
				t.Fatalf("compatible saved run did not admit the real writer: %v", err)
			}
			var extensions int
			if err := store.Reader.QueryRowContext(ctx, "SELECT count(*) FROM _otto_go_migrations").Scan(&extensions); err != nil || extensions != 3 {
				t.Fatalf("compatible writer did not create the real extension ledger: %v", err)
			}
			if got := state.ReadActiveCheckReleaseEvidence(t, store.Reader); !reflect.DeepEqual(got, original) {
				t.Fatal("writer admission alone changed original saved records")
			}
			if err := store.Close(); err != nil {
				t.Fatal(err)
			}
			store = nil
			closed := activeCheckFingerprint(t, path)
			if !os.SameFile(before.info, closed.info) {
				t.Fatal("writer replaced the original fixture")
			}
		})
	}
}

// No Service or recovery writer is constructed. The saved donor's running
// outer node is supplied to the real pure classifier with projected checkpoints.
func checkActiveLogRecoveryDecision(t *testing.T, definition state.SelectedReleaseWorkflow, want workflows.ResumeKind) {
	t.Helper()
	graph, parseErr := workflows.ParseGraph([]byte(definition.GraphJSON))
	if parseErr != nil {
		t.Fatal(parseErr)
	}
	run := workflows.WorkflowRun{Status: workflows.RunRunning, Nodes: []workflows.NodeRunState{
		{NodeID: "start", Status: workflows.NodeSuccess},
		{NodeID: "goal", Status: workflows.NodeRunning},
	}}
	for _, raw := range definition.CheckpointJSON {
		checkpoint, parseErr := workflows.ParseWorkflowCheckpoint([]byte(raw))
		if parseErr != nil {
			t.Fatal(parseErr)
		}
		run.Checkpoints = append(run.Checkpoints, checkpoint)
	}
	if got := workflows.ClassifyResume(graph, run, nil); got.Kind != want {
		t.Fatalf("saved checkpoint recovery classification = %v, want %v", got.Kind, want)
	}
}

func int64ptr(v int64) *int64 { return &v }

func activeCheckReadEvidence(t *testing.T, path, status, kind string, version *int64) any {
	t.Helper()
	dsn := url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro&immutable=1&_query_only=1"}
	reader, err := sql.Open("sqlite3", dsn.String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := reader.Close(); err != nil {
			t.Error(err)
		}
	}()
	var savedStatus string
	var savedVersion *int64
	if err := reader.QueryRow("SELECT status, workflow_version FROM workflow_runs WHERE id='fixture-check-run'").Scan(&savedStatus, &savedVersion); err != nil ||
		savedStatus != status || !reflect.DeepEqual(savedVersion, version) {
		t.Fatalf("unexpected fixture run status or version: %v", err)
	}
	var outerKind, innerKind string
	if err := reader.QueryRow(`SELECT json_extract(checkpoint_json,'$.kind') FROM workflow_checkpoints
		WHERE node_id='goal' AND json_extract(checkpoint_json,'$.iteration')=0
		  AND json_extract(checkpoint_json,'$.step_index')=0`).Scan(&outerKind); err != nil || outerKind != "loop" {
		t.Fatalf("missing the signed outer sentinel checkpoint: %v", err)
	}
	if err := reader.QueryRow(`SELECT json_extract(checkpoint_json,'$.kind') FROM workflow_checkpoints
		WHERE node_id='goal#1.1' AND json_extract(checkpoint_json,'$.iteration')=1
		  AND json_extract(checkpoint_json,'$.step_index')=1`).Scan(&innerKind); err != nil || innerKind != kind {
		t.Fatalf("missing the exact inner checkpoint kind: %v", err)
	}
	wantReceipts := 0
	if kind == "check" {
		wantReceipts = 1
	}
	for _, item := range []struct {
		query string
		want  int
	}{
		{"SELECT count(*) FROM _sqlx_migrations", 258},
		{"SELECT count(*) FROM sqlite_schema WHERE name='_otto_go_migrations'", 0},
		{"SELECT count(*) FROM workflow_checkpoints WHERE run_id='fixture-check-run'", 3},
		{"SELECT count(*) FROM workflow_checkpoints WHERE node_id='goal#1.0' AND json_extract(checkpoint_json,'$.status')='success'", 1},
		{"SELECT count(*) FROM workflow_verification_receipts WHERE run_id='fixture-check-run'", wantReceipts},
	} {
		var got int
		if err := reader.QueryRow(item.query).Scan(&got); err != nil || got != item.want {
			t.Fatalf("invalid retained fixture rows: %v", err)
		}
	}
	return state.ReadActiveCheckReleaseEvidence(t, reader)
}

type activeCheckPhysical struct {
	info os.FileInfo
	hash [sha256.Size]byte
}

func activeCheckFingerprint(t *testing.T, path string) activeCheckPhysical {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 {
		t.Fatalf("expected the owner-only database: %v", err)
	}
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if _, err := os.Lstat(path + suffix); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("unexpected fixture sidecar %s: %v", suffix, err)
		}
	}
	contents, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return activeCheckPhysical{info, sha256.Sum256(contents)}
}

func checkActiveCheckFingerprint(t *testing.T, a, b activeCheckPhysical) {
	t.Helper()
	if !os.SameFile(a.info, b.info) || a.info.Size() != b.info.Size() || a.info.ModTime() != b.info.ModTime() ||
		a.info.Mode() != b.info.Mode() || a.hash != b.hash {
		t.Fatal("pre-writer decision altered the physical database")
	}
}
