package aws

import (
	"encoding/json"
	"errors"
	"otto/internal/connectionsrepo"
	"otto/internal/core"
	"reflect"
	"strings"
	"testing"
)

// Decode the exact original JSON fixture with the production number semantics.
func originalAWSJSON(t *testing.T, raw string) any {
	t.Helper()
	v, e := ParseStdout(raw)
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func originalAWSWire(t *testing.T, v any) map[string]any {
	t.Helper()
	raw, e := json.Marshal(v)
	if e != nil {
		t.Fatal(e)
	}
	out, e := ParseStdout(string(raw))
	if e != nil {
		t.Fatal(e)
	}
	return out.(map[string]any)
}

// Original source: crates/otto-aws/src/athena.rs::prod_ddl_dml_needs_confirm; source case SHA256 be43d17df50c005e6de8c12f739d989efaf580210a41e499d526e3bcee734784.
func TestOriginalAWSCase009(t *testing.T) {
	for _, sql := range []string{"DROP TABLE logs", "INSERT INTO t SELECT * FROM s", "CREATE TABLE t AS SELECT 1", "ALTER TABLE t ADD COLUMNS (c int)", "MSCK REPAIR TABLE t", "UNLOAD (SELECT 1) TO 's3://b/p' WITH (format = 'PARQUET')", "EXPLAIN ANALYZE SELECT 1", "  -- note\n delete from t where x = 1", "/* c */ MERGE INTO t USING s ON t.id = s.id WHEN MATCHED THEN DELETE"} {
		// source-assert: 1
		if AthenaSQLIsRead(sql) {
			t.Fatal("write treated as read")
		}
		e := EnsureAthenaProdConfirmed(connectionsrepo.Prod, sql, false, false)

		// source-assert: 2
		if e == nil || !strings.Contains(e.Error(), "confirm_required") {
			t.Fatal("missing confirmation diagnostic")
		}

		// source-assert: 3
		if EnsureAthenaProdConfirmed(connectionsrepo.Prod, sql, true, false) != nil {
			t.Fatal("confirmed human production write denied")
		}

		// source-assert: 4
		if EnsureAthenaProdConfirmed(connectionsrepo.Dev, sql, false, false) != nil {
			t.Fatal("development write denied")
		}
		e = EnsureAthenaProdConfirmed(connectionsrepo.Prod, sql, true, true)
		var typed core.Error

		// source-assert: 5
		if !errors.As(e, &typed) || typed.Kind != core.Forbidden {
			t.Fatal("agent production self-confirmation not forbidden")
		}

		// source-assert: 6
		if EnsureAthenaProdConfirmed(connectionsrepo.Dev, sql, true, true) != nil {
			t.Fatal("development agent write denied")
		}
	}
	for _, sql := range []string{"SELECT 1", "with x as (select 1) select * from x", "(SELECT 1) UNION (SELECT 2)", "SHOW TABLES", "DESCRIBE t", "EXPLAIN SELECT * FROM t", "-- hi\nSELECT 1"} {
		// source-assert: 7
		if !AthenaSQLIsRead(sql) {
			t.Fatal("read rejected")
		}

		// source-assert: 8
		if EnsureAthenaProdConfirmed(connectionsrepo.Prod, sql, false, false) != nil {
			t.Fatal("production read requires confirmation")
		}

		// source-assert: 9
		if EnsureAthenaProdConfirmed(connectionsrepo.Prod, sql, true, true) != nil {
			t.Fatal("agent production read denied")
		}
	}
}

// Original source: crates/otto-aws/src/athena.rs::workgroups_and_output_location; source case SHA256 9fb36ed1d77dc52ac873ec0492a823712bbe96d66c4c240066809d2215a71714.
func TestOriginalAWSCase010(t *testing.T) {
	w := NormalizeAthenaWorkgroups(originalAWSJSON(t, `{"WorkGroups": [{"Name": "primary", "State": "ENABLED", "CreationTime": "2020-01-01T00:00:00+00:00"}, {"Name": "analytics", "State": "DISABLED"}]}`))

	// source-assert: 1
	if w[0].Name != "primary" {
		t.Fatal("workgroup first name")
	}

	// source-assert: 2
	if w[1].State != "DISABLED" {
		t.Fatal("disabled workgroup state")
	}
	d := originalAWSJSON(t, `{"WorkGroup": {"Name": "primary", "State": "ENABLED", "Configuration": {"ResultConfiguration": {"OutputLocation": "s3://athena-results/primary/"}, "EnforceWorkGroupConfiguration": false}}}`)

	// source-assert: 3
	if WorkgroupOutputLocation(d) == nil || *WorkgroupOutputLocation(d) != "s3://athena-results/primary/" {
		t.Fatal("output location")
	}

	// source-assert: 4
	if WorkgroupOutputLocation(originalAWSJSON(t, `{"WorkGroup":{"Configuration":{}}}`)) != nil {
		t.Fatal("missing output location")
	}

}

// Original source: crates/otto-aws/src/athena.rs::databases_and_tables; source case SHA256 e5d3fc050fba938e7e95822528dc2feaf200ebbf1af08ed92c5e641d84c035a1.
func TestOriginalAWSCase011(t *testing.T) {
	v := originalAWSJSON(t, `{"DatabaseList": [{"Name": "default"}, {"Name": "logs", "Description": "x"}]}`)

	// source-assert: 1
	if !reflect.DeepEqual(NormalizeAthenaDatabases(v), []string{"default", "logs"}) {
		t.Fatal("database names")
	}
	tables := NormalizeAthenaTables(originalAWSJSON(t, `{"TableMetadataList": [{"Name": "events", "CreateTime": "2024-01-01T00:00:00+00:00", "TableType": "EXTERNAL_TABLE", "Columns": [{"Name": "id", "Type": "bigint"}, {"Name": "payload", "Type": "string"}], "PartitionKeys": [{"Name": "dt", "Type": "string"}], "Parameters": {"EXTERNAL": "TRUE"}}]}`))

	// source-assert: 2
	if tables[0].Name != "events" {
		t.Fatal("table field")
	}

	// source-assert: 3
	if len(tables[0].Columns) != 3 {
		t.Fatal("table field")
	}

	// source-assert: 4
	if tables[0].Columns[2].Name != "dt" {
		t.Fatal("table field")
	}
	j := originalAWSWire(t, tables[0])

	// source-assert: 5
	if j["type"] != "EXTERNAL_TABLE" {
		t.Fatal("table wire type")
	}

	// source-assert: 6
	if j["columns"].([]any)[0].(map[string]any)["type"] != "bigint" {
		t.Fatal("column wire type")
	}

}

// Original source: crates/otto-aws/src/athena.rs::history_and_status_normalize; source case SHA256 100e4e34bc4a92ac8135f26091ddb7e6c783cf03e5640054448e347fb01d4a46.
func TestOriginalAWSCase012(t *testing.T) {
	ex := NormalizeAthenaExecutions(originalAWSJSON(t, `{"QueryExecutions": [{"QueryExecutionId": "q1", "Query": "select 1", "StatementType": "DML", "Status": {"State": "SUCCEEDED", "SubmissionDateTime": "2024-06-01T10:00:00+00:00", "CompletionDateTime": "2024-06-01T10:00:02+00:00"}, "Statistics": {"EngineExecutionTimeInMillis": 1500, "DataScannedInBytes": 2048, "TotalExecutionTimeInMillis": 2100}}], "UnprocessedQueryExecutionIds": []}`))

	// source-assert: 1
	if ex[0].ID != "q1" {
		t.Fatal("execution field")
	}

	// source-assert: 2
	if ex[0].State != "SUCCEEDED" {
		t.Fatal("execution field")
	}

	// source-assert: 3
	if ex[0].DataScannedBytes == nil || *ex[0].DataScannedBytes != 2048 {
		t.Fatal("execution field")
	}

	// source-assert: 4
	if ex[0].ExecutionMS == nil || *ex[0].ExecutionMS != 2100 {
		t.Fatal("execution field")
	}
	s := NormalizeAthenaStatus(originalAWSJSON(t, `{"QueryExecution": {"QueryExecutionId": "q2", "Status": {"State": "FAILED", "StateChangeReason": "SYNTAX_ERROR: line 1:8: Column 'x' cannot be resolved", "AthenaError": {"ErrorCategory": 2}}, "Statistics": {"TotalExecutionTimeInMillis": 300, "DataScannedInBytes": 0}}}`))

	// source-assert: 5
	if s.State != "FAILED" {
		t.Fatal("status field")
	}

	// source-assert: 6
	if s.Reason == nil || !strings.HasPrefix(*s.Reason, "SYNTAX_ERROR") {
		t.Fatal("status field")
	}

	// source-assert: 7
	if s.Stats.ExecutionMS != 300 {
		t.Fatal("status field")
	}

}

// Original source: crates/otto-aws/src/athena.rs::results_convert_to_query_result_and_drop_header; source case SHA256 4a3298a52c549739d5c851adddf1ce3a592bdd544f1e1ad8a161acc7bbc98634.
func TestOriginalAWSCase013(t *testing.T) {
	v := originalAWSJSON(t, `{"UpdateCount": 0, "ResultSet": {"Rows": [
                {"Data": [{"VarCharValue": "id"}, {"VarCharValue": "name"}]},
                {"Data": [{"VarCharValue": "1"}, {"VarCharValue": "alice"}]},
                {"Data": [{"VarCharValue": "2"}, {}]}
              ], "ResultSetMetadata": {"ColumnInfo": [
                {"CatalogName": "hive", "Name": "id", "Label": "id", "Type": "bigint", "Precision": 19, "Nullable": "UNKNOWN"},
                {"CatalogName": "hive", "Name": "name", "Label": "name", "Type": "varchar", "Precision": 2147483647, "Nullable": "UNKNOWN"}
              ]}}, "NextToken": "tok2"}`)
	r, next := AthenaResults(v, true, 2100, 2048)

	// source-assert: 1
	if len(r.Columns) != 2 {
		t.Fatal("query result field")
	}

	// source-assert: 2
	if r.Columns[0].TypeHint == nil || *r.Columns[0].TypeHint != "bigint" {
		t.Fatal("query result field")
	}

	// source-assert: 3
	if len(r.Rows) != 2 {
		t.Fatal("query result field")
	}

	// source-assert: 4
	if !reflect.DeepEqual(r.Rows[0], []any{"1", "alice"}) {
		t.Fatal("query result field")
	}

	// source-assert: 5
	if r.Rows[1][1] != nil {
		t.Fatal("query result field")
	}

	// source-assert: 6
	if r.Stats.RowCount != 2 {
		t.Fatal("query result field")
	}

	// source-assert: 7
	if r.Stats.BytesRead == nil || *r.Stats.BytesRead != 2048 {
		t.Fatal("query result field")
	}

	// source-assert: 8
	if !r.Truncated {
		t.Fatal("query result field")
	}

	// source-assert: 9
	if next == nil || *next != "tok2" {
		t.Fatal("query result field")
	}
	j := originalAWSWire(t, r)
	_, hasTypeHint := j["columns"].([]any)[0].(map[string]any)["type_hint"]

	// source-assert: 10
	if !hasTypeHint {
		t.Fatal("wire type_hint missing")
	}

	// source-assert: 11
	if j["stats"].(map[string]any)["duration_ms"] != json.Number("2100") {
		t.Fatal("wire duration")
	}
	r2, next2 := AthenaResults(originalAWSJSON(t, `{"ResultSet":{"Rows":[{"Data":[{"VarCharValue":"id"},{"VarCharValue":"name"}]}],"ResultSetMetadata":{"ColumnInfo":[{"Name":"id","Type":"bigint"},{"Name":"name","Type":"varchar"}]}}}`), false, 0, 0)

	// source-assert: 12
	if len(r2.Rows) != 1 {
		t.Fatal("second page header removed")
	}

	// source-assert: 13
	if next2 != nil || r2.Truncated {
		t.Fatal("last page token/truncated")
	}

}

// Original source: crates/otto-aws/src/athena.rs::validators; source case SHA256 7128bba308aa6ec49c8a6644ccd353a108483265e39f10be9a01d232e3bf9261.
func TestOriginalAWSCase014(t *testing.T) {

	// source-assert: 1
	if ValidateAthenaQueryID("6b4f1b8e-1c2d-4e5f-8a9b-0c1d2e3f4a5b") != nil {
		t.Fatal("valid query ID")
	}

	// source-assert: 2
	if ValidateAthenaQueryID("x y") == nil {
		t.Fatal("invalid query ID")
	}

	// source-assert: 3
	if validateAthenaIdent("database", "my_db-1") != nil {
		t.Fatal("valid identifier")
	}

	// source-assert: 4
	if validateAthenaIdent("database", "db; drop") == nil {
		t.Fatal("invalid identifier")
	}

}
