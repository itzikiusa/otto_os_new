package state

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"testing"
)

const selectedReleaseCheckFixtureTime = "2026-12-06T00:00:00Z"

const selectedReleaseCheckFixtureGraph = `{
  "nodes":[
    {"id":"start","kind":"log","name":"Start","params":{}},
    {"id":"goal","kind":"loop","name":"Goal","params":{"max_iterations":3,"steps":[
      {"kind":"log","name":"work"},
      %s,
      {"kind":"log","name":"after"}
    ]}}
  ],
  "edges":[{"id":"start-goal","source":"start","target":"goal"}]
}`

// The criterion's field order is that of signed Criterion. Its serialized
// bytes are the authority for the revision in the recorded person's decision.
const selectedReleaseCheckHumanCriterion = `{"id":"review","text":"fixture work was reviewed","verify":"human","how":"inspect the fixture marker"}`

func seedSelectedReleaseCheckFixture(t *testing.T, path, pinned, live, activeKind string) {
	t.Helper()
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	selector := url.URL{Scheme: "file", Path: path, RawQuery: "mode=rw&_foreign_keys=on"}
	db, err := sql.Open("sqlite3", selector.String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	}()
	tx, err := db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := tx.ExecContext(t.Context(), query, args...); err != nil {
			t.Fatal(err)
		}
	}
	const nodes = `[{"node_id":"start","status":"success","output":{"marker":"completed start"}},{"node_id":"goal","status":"running","started_at":"2026-12-06T00:00:00Z","attempts":1}]`
	exec(`INSERT INTO workflows(id,workspace_id,name,graph_json,created_by,created_at,updated_at,version)
		VALUES('fixture-check-workflow','fixture-workspace','Fixture workflow',?,'fixture-owner',?,?,2)`, live, selectedReleaseCheckFixtureTime, selectedReleaseCheckFixtureTime)
	exec(`INSERT INTO workflow_versions(id,workflow_id,version,name,graph_json,note,created_by,created_at) VALUES
		('fixture-v1','fixture-check-workflow',1,'Fixture workflow',?,'initial','fixture-owner',?),
		('fixture-v2','fixture-check-workflow',2,'Fixture workflow',?,'edited','fixture-owner',?)`, pinned, selectedReleaseCheckFixtureTime, live, selectedReleaseCheckFixtureTime)
	exec(`INSERT INTO workflow_runs(id,workflow_id,workspace_id,status,input_json,nodes_json,started_at,workflow_version,created_by,rev)
		VALUES('fixture-check-run','fixture-check-workflow','fixture-workspace','running','{"fixture":true}',?,?,1,'fixture-owner',17)`, nodes, selectedReleaseCheckFixtureTime)

	const checkpoint = `{"node_id":%q,"loop_id":"goal","iteration":%d,"step_index":%d,"kind":%q,"name":%q,"status":%q,"attempts":1,"input":{},"output":%s,"error":null,"updated_at":%q}`
	for _, cp := range []struct {
		id, kind, name, status, output string
		iteration, index               int
	}{
		{"goal", "loop", "Goal", "running", "null", 0, 0},
		{"goal#1.0", "log", "work", "success", `{"marker":"completed inner work"}`, 1, 0},
		{"goal#1.1", activeKind, "check", "running", "null", 1, 1},
	} {
		body := fmt.Sprintf(checkpoint, cp.id, cp.iteration, cp.index, cp.kind, cp.name, cp.status, cp.output, selectedReleaseCheckFixtureTime)
		exec(`INSERT INTO workflow_checkpoints(run_id,node_id,checkpoint_json) VALUES('fixture-check-run',?,?)`, cp.id, body)
	}
	if activeKind == "check" {
		const waitID = "01J00000000000000000000002"
		const progress = `[{"node_id":"goal","status":"running","phase":"needs_you","attention":{"kind":"verify","text":"Check that fixture work was reviewed","since":%q,"request_id":%q,"criterion_id":"review"}}]`
		exec(`UPDATE workflow_runs SET progress_json=? WHERE id='fixture-check-run'`, fmt.Sprintf(progress, selectedReleaseCheckFixtureTime, waitID))
		const entry = `{"kind":"verify","ask":"review","text":"Observed the fixture marker","met":true,"revision":"%x","iteration":1,"by":"Owner","at":%q}`
		receipt := fmt.Sprintf(entry, sha256.Sum256([]byte(selectedReleaseCheckHumanCriterion)), selectedReleaseCheckFixtureTime)
		// Reproduce the signed insert boundary: the saved receipt is present,
		// but the running loop and its nested Check have not settled yet.
		inserted, err := tx.ExecContext(t.Context(), `INSERT INTO workflow_verification_receipts(run_id,node_id,wait_id,entry_json)
			SELECT id,'goal',?1,?2 FROM workflow_runs WHERE id='fixture-check-run' AND status='running' AND EXISTS(
				SELECT 1 FROM json_each(progress_json) WHERE json_extract(value,'$.node_id')='goal'
				AND json_extract(value,'$.attention.kind')='verify' AND json_extract(value,'$.attention.request_id')=?1
			)`, waitID, receipt)
		if err != nil {
			t.Fatal(err)
		}
		if count, err := inserted.RowsAffected(); err != nil || count != 1 {
			t.Fatalf("saved receipt did not bind to the outstanding signed wait: %v", err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

type selectedReleaseCheckSavedEvidence struct {
	ledger string
	rows   []string
}

func readSelectedReleaseCheckSavedEvidence(t *testing.T, db *sql.DB) selectedReleaseCheckSavedEvidence {
	t.Helper()
	result := selectedReleaseCheckSavedEvidence{ledger: existingLedgerWitness(t, db)}
	for _, query := range []string{
		`SELECT * FROM workflows WHERE id='fixture-check-workflow'`,
		`SELECT * FROM workflow_versions WHERE workflow_id='fixture-check-workflow' ORDER BY version`,
		`SELECT * FROM workflow_runs WHERE id='fixture-check-run'`,
		`SELECT * FROM workflow_checkpoints WHERE run_id='fixture-check-run' ORDER BY node_id`,
		`SELECT * FROM workflow_verification_receipts WHERE run_id='fixture-check-run' ORDER BY node_id,wait_id`,
	} {
		part := func() []string {
			rows, err := db.QueryContext(t.Context(), query)
			if err != nil {
				t.Fatal(err)
			}
			defer rows.Close()
			columns, err := rows.Columns()
			if err != nil {
				t.Fatal(err)
			}
			part := []string{query}
			for rows.Next() {
				values := make([]any, len(columns))
				dest := make([]any, len(columns))
				for i := range values {
					dest[i] = &values[i]
				}
				if err := rows.Scan(dest...); err != nil {
					t.Fatal(err)
				}
				data, err := json.Marshal(values)
				if err != nil {
					t.Fatal(err)
				}
				part = append(part, string(data))
			}
			if err := rows.Err(); err != nil {
				t.Fatal(err)
			}
			return part
		}()
		result.rows = append(result.rows, part...)
	}
	return result
}

// These test-only exports let state_test use the real Workflows policy without
// introducing a state -> workflows dependency in production or internal tests.
func ActiveCheckReleaseFixtureGraphs(t *testing.T) (check, log string) {
	t.Helper()
	checkStep := `{"kind":"check","name":"check","params":{"criteria":[` + selectedReleaseCheckHumanCriterion + `]}}`
	logStep := `{"kind":"log","name":"check","params":{"message":"check is a label here"}}`
	return fmt.Sprintf(selectedReleaseCheckFixtureGraph, checkStep), fmt.Sprintf(selectedReleaseCheckFixtureGraph, logStep)
}

func NewActiveCheckReleaseFixture(t *testing.T, pinned, live, kind string) string {
	t.Helper()
	path := existingReleaseFixture(t)
	seedSelectedReleaseCheckFixture(t, path, pinned, live, kind)
	return path
}

func ReadActiveCheckReleaseEvidence(t *testing.T, reader *sql.DB) any {
	t.Helper()
	return readSelectedReleaseCheckSavedEvidence(t, reader)
}
