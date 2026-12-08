package aws

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"otto/internal/auth"
	"otto/internal/connectionsrepo"
	"strings"
	"testing"
)

func TestSourceAthenaProductionConfirmationAndResultShape(t *testing.T) {
	for _, sql := range []string{"DROP TABLE logs", "INSERT INTO t SELECT * FROM s", "CREATE TABLE t AS SELECT 1", "ALTER TABLE t ADD COLUMNS (c int)", "MSCK REPAIR TABLE t", "UNLOAD (SELECT 1) TO 's3://b/p'", "EXPLAIN ANALYZE SELECT 1", "-- note\n delete from t", "/*c*/ MERGE INTO t"} {
		if AthenaSQLIsRead(sql) {
			t.Fatal(sql)
		}
		if EnsureAthenaProdConfirmed(connectionsrepo.Prod, sql, false, false) == nil || EnsureAthenaProdConfirmed(connectionsrepo.Prod, sql, true, true) == nil {
			t.Fatal(sql)
		}
		if e := EnsureAthenaProdConfirmed(connectionsrepo.Prod, sql, true, false); e != nil {
			t.Fatal(e)
		}
	}
	for _, sql := range []string{"SELECT 1", "with x as (select 1) select * from x", "(SELECT 1) UNION (SELECT 2)", "SHOW TABLES", "DESCRIBE t", "EXPLAIN SELECT * FROM t", "-- hi\nSELECT 1"} {
		if !AthenaSQLIsRead(sql) {
			t.Fatal(sql)
		}
	}
	v, _ := ParseStdout(`{"ResultSet":{"Rows":[{"Data":[{"VarCharValue":"id"},{"VarCharValue":"name"}]},{"Data":[{"VarCharValue":"1"},{}]}],"ResultSetMetadata":{"ColumnInfo":[{"Name":"id","Type":"bigint"},{"Name":"name","Type":"varchar"}]}},"NextToken":"tok2"}`)
	result, next := AthenaResults(v, true, 2100, 2048)
	if len(result.Rows) != 1 || result.Rows[0][1] != nil || result.Stats.RowCount != 1 || result.Stats.BytesRead == nil || *result.Stats.BytesRead != 2048 || !result.Truncated || next == nil {
		t.Fatal(result, next)
	}
	second, _ := AthenaResults(v, false, 0, 0)
	if len(second.Rows) != 2 {
		t.Fatal("second-page header removed")
	}
	tablesV, _ := ParseStdout(`{"TableMetadataList":[{"Name":"events","Columns":[{"Name":"id","Type":"bigint"}],"PartitionKeys":[{"Name":"dt","Type":"string"}]}]}`)
	tables := NormalizeAthenaTables(tablesV)
	if len(tables) != 1 || len(tables[0].Columns) != 2 || tables[0].Columns[1].Name != "dt" {
		t.Fatal(tables)
	}
}
func TestSourceAthenaRealCLIStartCatalogHistoryAndNativeStatus(t *testing.T) {
	s, root, _, _ := serviceFixture(t)
	ctx := context.Background()
	a, e := s.Create(ctx, root.ID, UpsertAccountRequest{Name: ptr("keys"), AuthMode: ptr(AccessKeys), AccessKeyID: ptr("A"), SecretAccessKey: ptr("private"), Environment: ptr(connectionsrepo.Prod)})
	if e != nil {
		t.Fatal(e)
	}
	row, e := s.Repo.Get(ctx, a.ID)
	if e != nil {
		t.Fatal(e)
	}
	bin, _ := s.binary()
	script := `#!/bin/sh
case "$2" in
 get-work-group) printf '{"WorkGroup":{"Configuration":{"ResultConfiguration":{"OutputLocation":"s3://private/results/"}}}}' ;;
 list-work-groups) printf '{"WorkGroups":[{"Name":"primary"}]}' ;;
 list-databases) printf '{"DatabaseList":[{"Name":"default"}]}' ;;
 list-table-metadata) printf '{"TableMetadataList":[{"Name":"t"}]}' ;;
 list-query-executions) printf '{"QueryExecutionIds":["q1"]}' ;;
 batch-get-query-execution) printf '{"QueryExecutions":[{"QueryExecutionId":"q1","Status":{"State":"SUCCEEDED"}}]}' ;;
 start-query-execution) printf '{"QueryExecutionId":"q1"}' ;;
 *) printf '{}' ;;
esac
`
	if e := os.WriteFile(bin, []byte(script), 0700); e != nil {
		t.Fatal(e)
	}
	if _, e := s.StartAthena(ctx, row, AthenaQueryRequest{SQL: "DROP TABLE t"}, nil); e == nil {
		t.Fatal("production write unconfirmed")
	}
	agent := auth.WithRequestCredential(ctx, auth.RequestCredential{Agent: true})
	if _, e := s.StartAthena(agent, row, AthenaQueryRequest{SQL: "DROP TABLE t", Confirm: true}, nil); e == nil {
		t.Fatal("agent self confirmed")
	}
	if start, e := s.StartAthena(ctx, row, AthenaQueryRequest{SQL: "SELECT 1"}, nil); e != nil || start.QueryExecutionID != "q1" {
		t.Fatal(start, e)
	}
	if v, e := s.AthenaWorkgroups(ctx, row, nil); e != nil || len(v.Workgroups) != 1 || v.Workgroups[0].OutputLocation == nil {
		t.Fatal(v, e)
	}
	if v, e := s.AthenaDatabases(ctx, row, AthenaCatalogQuery{}); e != nil || len(v.Databases) != 1 {
		t.Fatal(v, e)
	}
	if v, e := s.AthenaTables(ctx, row, AthenaCatalogQuery{Database: ptr("default")}); e != nil || len(v.Tables) != 1 {
		t.Fatal(v, e)
	}
	if v, e := s.AthenaHistory(ctx, row, AthenaHistoryQuery{}); e != nil || len(v.Executions) != 1 {
		t.Fatal(v, e)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.Header.Get("X-Amz-Target"), "GetQueryExecution") {
			io.WriteString(w, `{"QueryExecution":{"Status":{"State":"SUCCEEDED"},"Statistics":{"TotalExecutionTimeInMillis":3,"DataScannedInBytes":8}}}`)
		} else {
			io.WriteString(w, `{"ResultSet":{"ResultSetMetadata":{"ColumnInfo":[{"Name":"id"}]},"Rows":[{"Data":[{"VarCharValue":"id"}]},{"Data":[{"VarCharValue":"1"}]}]},"NextToken":"next"}`)
		}
	}))
	defer server.Close()
	s.native = NewNativeClient(NativeOptions{Endpoint: server.URL})
	before := s.runner.Stats().SpawnedTotal
	status, e := s.AthenaStatus(ctx, row, "q1", AthenaStatusQuery{})
	if e != nil || status.State != "SUCCEEDED" || status.Result == nil || len(status.Result.Rows) != 1 || status.NextToken == nil || *status.NextToken != "n1:next" {
		t.Fatal(status, e)
	}
	if s.runner.Stats().SpawnedTotal != before {
		t.Fatal("native status spawned")
	}
	s.native = NewNativeClient(NativeOptions{Mode: NativeOff})
	if _, e := s.AthenaStatus(ctx, row, "q1", AthenaStatusQuery{Token: ptr("n1:next")}); e == nil || !strings.Contains(e.Error(), "page token has expired") {
		t.Fatal(e)
	}
	if e := s.CancelAthena(ctx, row, "q1", nil); e != nil {
		t.Fatal(e)
	}
}
