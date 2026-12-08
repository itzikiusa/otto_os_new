package awshttp

import (
	"bytes"
	"context"
	"database/sql"
	"os"
	"otto/internal/access"
	"path/filepath"
	"strings"
	"testing"
)

func TestAWSHTTPSourceAthenaAndLogsBindings(t *testing.T) {
	f := setup(t)
	id := f.create(t)
	bin := filepath.Join(f.dir, "aws")
	raw, e := os.ReadFile(bin)
	if e != nil {
		t.Fatal(e)
	}
	raw = bytes.Replace(raw, []byte("  *)"), []byte(`  "athena list-databases") echo '{"DatabaseList":[{"Name":"default"}]}';exit 0;;
  "athena list-table-metadata") echo '{"TableMetadataList":[{"Name":"t"}]}';exit 0;;
  "athena list-query-executions") echo '{"QueryExecutionIds":["q1"]}';exit 0;;
  "athena batch-get-query-execution") echo '{"QueryExecutions":[{"QueryExecutionId":"q1"}]}';exit 0;;
  "athena start-query-execution") echo '{"QueryExecutionId":"q1"}';exit 0;;
  "athena get-query-execution") echo '{"QueryExecution":{"Status":{"State":"SUCCEEDED"}}}';exit 0;;
  "athena get-query-results") echo '{"ResultSet":{"ResultSetMetadata":{"ColumnInfo":[{"Name":"id"}]},"Rows":[{"Data":[{"VarCharValue":"id"}]},{"Data":[{"VarCharValue":"1"}]}]}}';exit 0;;
  "athena stop-query-execution"|"logs stop-query") echo '{}';exit 0;;
  "logs describe-log-groups") echo '{"logGroups":[{"logGroupName":"/g"}]}';exit 0;;
  "logs describe-log-streams") echo '{"logStreams":[{"logStreamName":"s"}]}';exit 0;;
  "logs filter-log-events") echo '{"events":[{"timestamp":1,"message":"hi"}]}';exit 0;;
  "logs start-query") echo '{"queryId":"q1"}';exit 0;;
  "logs get-query-results") echo '{"status":"Complete","results":[]}';exit 0;;
  *)`), 1)
	if e = os.WriteFile(bin, raw, 0700); e != nil {
		t.Fatal(e)
	}
	base := "/aws/accounts/" + id
	for _, path := range []string{"athena/workgroups", "athena/databases", "athena/tables?database=default", "athena/history", "athena/query/q1", "logs/groups", "logs/streams?group=%2Fg", "logs/events?group=%2Fg", "logs/insights/q1"} {
		w := f.call("GET", base+"/"+path, "")
		if w.Code != 200 {
			t.Fatal(path, w.Code, w.Body.String())
		}
	}
	for _, tc := range []struct {
		path, body string
		status     int
	}{{"athena/query", `{"sql":"select 1","output_location":"s3://private/results/"}`, 200}, {"athena/query/q1/cancel", "", 204}, {"logs/insights", `{"groups":["/g"],"query":"fields @message","start":0,"end":60000}`, 200}, {"logs/insights/q1/stop", "", 204}} {
		w := f.call("POST", base+"/"+tc.path, tc.body)
		if w.Code != tc.status {
			t.Fatal(tc.path, w.Code, w.Body.String())
		}
	}
	var count int
	if e := f.store.Reader.QueryRow("SELECT count(*) FROM audit_log WHERE action='aws.athena.execute'").Scan(&count); e != nil || count != 1 {
		t.Fatal(count, e)
	}
}
func TestAWSHTTPSourceMetricsSingleCallCacheAndNamespaceGate(t *testing.T) {
	f := setup(t)
	id := f.create(t)
	path := "/aws/accounts/" + id + "/metrics?namespace=AWS%2FSQS&dim_value=orders"
	before := f.svc.CLIStats().SpawnedTotal
	for range 2 {
		w := f.call("GET", path, "")
		if w.Code != 200 || !strings.Contains(w.Body.String(), `"namespace":"AWS/SQS"`) {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	if after := f.svc.CLIStats().SpawnedTotal; after != before+1 {
		t.Fatal(before, after)
	}
	ctx := context.Background()
	if e := f.store.WithWrite(ctx, func(tx *sql.Tx) error {
		_, e := tx.Exec("INSERT INTO user_feature_grants(user_id,feature,capability) VALUES(?,?,?)", f.user.ID, "aws", "view")
		return e
	}); e != nil {
		t.Fatal(e)
	}
	repo := access.NewResourceAccessRepo(f.store)
	policy, e := repo.GetPolicy(ctx, access.AWSAccount, id)
	if e != nil {
		t.Fatal(e)
	}
	policy.Rules = append(policy.Rules, access.AccessRule{ID: "metrics-reader", SubjectKind: access.SubjectUser, SubjectID: f.user.ID, Effect: access.Allow, Operations: []string{"discover", "metrics"}, GrantableOperations: []string{}})
	if _, e := repo.PutPolicy(ctx, policy, policy.Revision, access.AccessActor{RealUserID: f.root.ID}); e != nil {
		t.Fatal(e)
	}
	f.actor = &f.user
	w := f.call("GET", path, "")
	if w.Code != 403 || !strings.Contains(w.Body.String(), "AWS/SQS metrics require aws_sqs:View") {
		t.Fatal(w.Code, w.Body.String())
	}
}
