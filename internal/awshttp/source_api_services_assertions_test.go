package awshttp

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"otto/internal/aws/metrics"
	"path/filepath"
	"strings"
	"testing"
)

// Original source: crates/otto-aws/tests/api.rs::s3_list_and_streamed_download; source case SHA256 2d255cff1ae8e4addad3fb43bc85e486f5eee436c8fe4061566e91dbb5ed5a57.
func TestOriginalAWSCase101(t *testing.T) {
	f := setup(t)
	_, a := originalHTTPObject(t, f, "POST", "/aws/accounts", originalHTTPProfile("s3", "s3-profile"))
	id := a["id"].(string)
	st, v := originalHTTPObject(t, f, "GET", "/aws/accounts/"+id+"/s3/buckets", "")

	// source-assert: 1
	if st != 200 {
		t.Fatal("list buckets status")
	}

	// source-assert: 2
	if v["buckets"].([]any)[0].(map[string]any)["name"] != "logs-prod" {
		t.Fatal("bucket name")
	}
	st, v = originalHTTPObject(t, f, "GET", "/aws/accounts/"+id+"/s3/buckets/logs-prod/objects?prefix=logs/&region=ap-southeast-2", "")

	// source-assert: 3
	if st != 200 {
		t.Fatal("S3 list objects field")
	}

	// source-assert: 4
	if v["prefixes"].([]any)[0] != "logs/2024/" {
		t.Fatal("S3 list objects field")
	}

	// source-assert: 5
	if v["objects"].([]any)[0].(map[string]any)["key"] != "logs/app.log" {
		t.Fatal("S3 list objects field")
	}

	// source-assert: 6
	if v["is_truncated"] != false {
		t.Fatal("S3 list objects field")
	}
	matched := false
	for _, line := range strings.Split(originalHTTPCalls(t, f), "\n") {
		if strings.Contains(line, "PROFILE=s3-profile REGION=ap-southeast-2") && strings.Contains(line, "list-objects-v2") {
			matched = true
		}
	}

	// source-assert: 7
	if !matched {
		t.Fatal("region override CLI env")
	}
	w := f.call("GET", "/aws/accounts/"+id+"/s3/buckets/logs-prod/download?key=logs/app.log", "")

	// source-assert: 8
	if w.Code != 200 {
		t.Fatal("streamed download status/body/header")
	}

	// source-assert: 9
	if w.Body.String() != "hello world" {
		t.Fatal("streamed download status/body/header")
	}

	// source-assert: 10
	if w.Header().Get("Content-Disposition") != `attachment; filename="app.log"` {
		t.Fatal("streamed download status/body/header")
	}

	// source-assert: 11
	if w.Header().Get("Content-Type") != "text/plain" {
		t.Fatal("streamed download status/body/header")
	}

	// source-assert: 12
	if w.Header().Get("Content-Length") != "11" {
		t.Fatal("streamed download status/body/header")
	}
	st, _ = originalHTTPValue(t, f, "GET", "/aws/accounts/"+id+"/s3/buckets/Bad_Bucket/objects", "")

	// source-assert: 13
	if st != 400 {
		t.Fatal("bad bucket status")
	}

}

// Original source: crates/otto-aws/tests/api.rs::rds_list_and_describe_are_read_only; source case SHA256 90dba2fbe99ff3056a4f2ada8a6edba00912dbb5edd2dfff2002eceeec871ad0.
func TestOriginalAWSCase103(t *testing.T) {
	f := setup(t)
	_, a := originalHTTPObject(t, f, "POST", "/aws/accounts", originalHTTPProfile("rds", "rds-profile"))
	id := a["id"].(string)
	st, v := originalHTTPObject(t, f, "GET", "/aws/accounts/"+id+"/rds/instances?region=us-east-1", "")
	instance := v["instances"].([]any)[0].(map[string]any)

	// source-assert: 1
	if st != 200 {
		t.Fatal("RDS list field")
	}

	// source-assert: 2
	if instance["identifier"] != "orders-db" {
		t.Fatal("RDS list field")
	}

	// source-assert: 3
	if instance["engine"] != "postgres" {
		t.Fatal("RDS list field")
	}

	// source-assert: 4
	if instance["port"] != json.Number("5432") {
		t.Fatal("RDS list field")
	}

	// source-assert: 5
	if instance["multi_az"] != true {
		t.Fatal("RDS list field")
	}

	// source-assert: 6
	if instance["tags"].(map[string]any)["env"] != "prod" {
		t.Fatal("RDS list field")
	}
	matched := false
	for _, line := range strings.Split(originalHTTPCalls(t, f), "\n") {
		if strings.Contains(line, "PROFILE=rds-profile REGION=us-east-1") && strings.Contains(line, "ARGS=rds describe-db-instances") {
			matched = true
		}
	}

	// source-assert: 7
	if !matched {
		t.Fatal("RDS CLI env/argv")
	}
	st, v = originalHTTPObject(t, f, "GET", "/aws/accounts/"+id+"/rds/instances/orders-db", "")

	// source-assert: 8
	if st != 200 {
		t.Fatal("RDS describe status")
	}

	// source-assert: 9
	if v["identifier"] != "orders-db" {
		t.Fatal("RDS describe identifier")
	}

	// source-assert: 10
	if v["raw"].(map[string]any)["DBInstanceClass"] != "db.r6g.large" {
		t.Fatal("raw class")
	}
	st, _ = originalHTTPValue(t, f, "GET", "/aws/accounts/"+id+"/rds/instances/bad_name", "")

	// source-assert: 11
	if st != 400 {
		t.Fatal("bad RDS identifier")
	}

}

// Original source: crates/otto-aws/tests/api.rs::import_kubeconfig_requires_root_and_creates_cluster_row; source case SHA256 8b14abb5b1174b1064eb307d97dc0c0560282f1b15c9768b64946e19cdf755da.
func TestOriginalAWSCase102(t *testing.T) {
	f := setup(t)
	_, a := originalHTTPObject(t, f, "POST", "/aws/accounts", originalHTTPProfile("eks", "eks-profile"))
	id := a["id"].(string)
	grantUser(t, f, "aws", "aws_eks")
	if e := f.store.WithWrite(context.Background(), func(tx *sql.Tx) error {
		_, e := tx.Exec("UPDATE user_feature_grants SET capability = 'edit' WHERE user_id = ? AND feature = 'aws_eks'", f.user.ID)
		return e
	}); e != nil {
		t.Fatal(e)
	}
	resourceUser(t, f, id, []string{"discover", "eks_import"}, nil)
	f.actor = &f.user
	uri := "/aws/accounts/" + id + "/eks/clusters/prod-eu/import-kubeconfig"
	st, _ := originalHTTPValue(t, f, "POST", uri, `{}`)

	// source-assert: 1
	if st != 403 {
		t.Fatal("missing Kubernetes grant")
	}
	grantUser(t, f, "kubernetes")
	if e := f.store.WithWrite(context.Background(), func(tx *sql.Tx) error {
		_, e := tx.Exec("UPDATE user_feature_grants SET capability = 'admin' WHERE user_id = ? AND feature = 'kubernetes'", f.user.ID)
		return e
	}); e != nil {
		t.Fatal(e)
	}
	st, _ = originalHTTPValue(t, f, "POST", uri, `{}`)

	// source-assert: 2
	if st != 403 {
		t.Fatal("delegated admin cannot attach native alias")
	}
	f.actor = &f.root
	st, c := originalHTTPObject(t, f, "POST", uri, `{"cluster_name_override":"prod-eu-otto","default_namespace":"apps"}`)

	// source-assert: 3
	if st != 201 {
		t.Fatal("imported cluster field")
	}

	// source-assert: 4
	if c["source"] != "eks" {
		t.Fatal("imported cluster field")
	}

	// source-assert: 5
	if c["name"] != "prod-eu-otto" {
		t.Fatal("imported cluster field")
	}

	// source-assert: 6
	if c["context_name"] != "prod-eu-otto" {
		t.Fatal("imported cluster field")
	}

	// source-assert: 7
	if c["default_namespace"] != "apps" {
		t.Fatal("imported cluster field")
	}

	// source-assert: 8
	if c["aws_account_id"] != id {
		t.Fatal("imported cluster field")
	}

	// source-assert: 9
	if c["environment"] != "prod" {
		t.Fatal("imported cluster field")
	}
	path := c["kubeconfig_path"].(string)
	relative, e := filepath.Rel(filepath.Join(f.dir, "kube"), path)

	// source-assert: 10
	if e != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(os.PathSeparator)) || filepath.IsAbs(relative) {
		t.Fatal("managed kubeconfig parent")
	}
	info, e := os.Stat(path)

	// source-assert: 11
	if e != nil || !info.Mode().IsRegular() {
		t.Fatal("kubeconfig regular file")
	}

	// source-assert: 12
	if info.Mode().Perm() != 0600 {
		t.Fatal("kubeconfig permissions")
	}
	var source, ctxName, params string
	var account *string
	if e = f.store.Reader.QueryRowContext(context.Background(), "SELECT source, context_name, aws_account_id, params_json FROM k8s_clusters WHERE id = ?", c["id"]).Scan(&source, &ctxName, &account, &params); e != nil {
		t.Fatal(e)
	}

	// source-assert: 13
	if source != "eks" {
		t.Fatal("persisted imported cluster")
	}

	// source-assert: 14
	if ctxName != "prod-eu-otto" {
		t.Fatal("persisted imported cluster")
	}

	// source-assert: 15
	if account == nil || *account != id {
		t.Fatal("persisted imported cluster")
	}

	// source-assert: 16
	if !strings.Contains(params, `"eks_cluster":"prod-eu"`) {
		t.Fatal("persisted imported cluster")
	}
	matched := false
	for _, line := range strings.Split(originalHTTPCalls(t, f), "\n") {
		if strings.Contains(line, "ARGS=eks update-kubeconfig --name prod-eu --kubeconfig") && strings.Contains(line, "--alias prod-eu-otto") {
			matched = true
		}
	}

	// source-assert: 17
	if !matched {
		t.Fatal("kubeconfig CLI argv")
	}
	var count int
	if e = f.store.Reader.QueryRowContext(context.Background(), "SELECT COUNT(*) FROM audit_log WHERE action = 'aws.eks.import_kubeconfig'").Scan(&count); e != nil {
		t.Fatal(e)
	}

	// source-assert: 18
	if count != 1 {
		t.Fatal("import audit count")
	}

}

// Original source: crates/otto-aws/tests/api.rs::cloudwatch_metrics_single_call_cached_and_service_gated; source case SHA256 f4e452b39255cd6cd00c206f84081f64cbdeae438abdfd8c402f593ecb4c1a33.
func TestOriginalAWSCase104(t *testing.T) {
	f := setup(t)
	_, a := originalHTTPObject(t, f, "POST", "/aws/accounts", originalHTTPProfile("cw", "cw-profile"))
	id := a["id"].(string)
	uri := "/aws/accounts/" + id + "/metrics?namespace=AWS/SQS&dim_name=QueueName&dim_value=orders.fifo&range=6h"
	st, m := originalHTTPObject(t, f, "GET", uri, "")

	// source-assert: 1
	if st != 200 {
		t.Fatal("metrics response field")
	}

	// source-assert: 2
	if m["namespace"] != "AWS/SQS" {
		t.Fatal("metrics response field")
	}

	// source-assert: 3
	if m["dim_name"] != "QueueName" {
		t.Fatal("metrics response field")
	}

	// source-assert: 4
	if m["dim_value"] != "orders.fifo" {
		t.Fatal("metrics response field")
	}

	// source-assert: 5
	if m["range"] != "6h" {
		t.Fatal("metrics response field")
	}

	// source-assert: 6
	if m["period_seconds"] != json.Number("300") {
		t.Fatal("metrics response field")
	}
	series := m["series"].([]any)

	// source-assert: 7
	if len(series) != len(metrics.Catalog(metrics.SQS, nil)) {
		t.Fatal("whole catalog response count")
	}
	var sent, delayed map[string]any
	for _, v := range series {
		row := v.(map[string]any)
		if row["id"] == "messages_sent" {
			sent = row
		}
		if row["id"] == "messages_delayed" {
			delayed = row
		}
	}
	if sent == nil || delayed == nil {
		t.Fatal("required metric missing")
	}

	// source-assert: 8
	if sent["metric"] != "NumberOfMessagesSent" {
		t.Fatal("source metrics values")
	}

	// source-assert: 9
	if sent["unit"] != "count" {
		t.Fatal("source metrics values")
	}

	// source-assert: 10
	if sent["current"] != json.Number("3") {
		t.Fatal("source metrics values")
	}

	// source-assert: 11
	if delayed["current"] != nil {
		t.Fatal("source metrics values")
	}
	allNull := true
	for _, p := range delayed["points"].([]any) {
		if p.(map[string]any)["v"] != nil {
			allNull = false
		}
	}

	// source-assert: 12
	if !allNull {
		t.Fatal("unreturned metric dense null points")
	}
	cwCalls := func() int {
		n := 0
		for _, l := range strings.Split(originalHTTPCalls(t, f), "\n") {
			if strings.Contains(l, "PROFILE=cw-profile") && strings.Contains(l, "ARGS=cloudwatch get-metric-data") {
				n++
			}
		}
		return n
	}

	// source-assert: 13
	if cwCalls() != 1 {
		t.Fatal("single metric-data call")
	}
	line := ""
	for _, l := range strings.Split(originalHTTPCalls(t, f), "\n") {
		if strings.Contains(l, "ARGS=cloudwatch get-metric-data") {
			line = l
			break
		}
	}

	// source-assert: 14
	if !strings.Contains(line, "--metric-data-queries file://") {
		t.Fatal("metric CLI argv")
	}

	// source-assert: 15
	if !strings.Contains(line, "--start-time ") || !strings.Contains(line, "--end-time ") {
		t.Fatal("metric CLI argv")
	}

	// source-assert: 16
	if !strings.Contains(line, "--scan-by TimestampAscending") {
		t.Fatal("metric CLI argv")
	}
	raw, e := os.ReadFile(filepath.Join(f.dir, "queries.json"))
	if e != nil {
		t.Fatal(e)
	}
	var arr []any
	d := json.NewDecoder(strings.NewReader(string(raw)))
	d.UseNumber()
	if e = d.Decode(&arr); e != nil {
		t.Fatal(e)
	}

	// source-assert: 17
	if len(arr) != len(metrics.Catalog(metrics.SQS, nil)) {
		t.Fatal("whole catalog request count")
	}
	stat := arr[0].(map[string]any)["MetricStat"].(map[string]any)
	metric := stat["Metric"].(map[string]any)
	dimension := metric["Dimensions"].([]any)[0].(map[string]any)

	// source-assert: 18
	if metric["Namespace"] != "AWS/SQS" {
		t.Fatal("metric query document field")
	}

	// source-assert: 19
	if dimension["Name"] != "QueueName" {
		t.Fatal("metric query document field")
	}

	// source-assert: 20
	if dimension["Value"] != "orders.fifo" {
		t.Fatal("metric query document field")
	}

	// source-assert: 21
	if stat["Period"] != json.Number("300") {
		t.Fatal("metric query document field")
	}
	entries, e := os.ReadDir(filepath.Join(f.dir, "tmp"))
	if e != nil && !os.IsNotExist(e) {
		t.Fatal(e)
	}

	// source-assert: 22
	if len(entries) != 0 {
		t.Fatal("scratch document cleanup")
	}
	st, m2 := originalHTTPObject(t, f, "GET", uri, "")

	// source-assert: 23
	if st != 200 {
		t.Fatal("cached metric status")
	}

	// source-assert: 24
	if m2["start"] != m["start"] {
		t.Fatal("cached metric start")
	}

	// source-assert: 25
	if cwCalls() != 1 {
		t.Fatal("cache must not repeat CLI")
	}
	for _, bad := range []string{"/metrics?namespace=AWS/Lambda&dim_value=fn", "/metrics?namespace=AWS/SQS&dim_value=orders&range=2h", "/metrics?namespace=AWS/SQS&dim_name=InstanceId&dim_value=orders", "/metrics?namespace=AWS/EC2&dim_value=i-1%20--debug"} {
		st, _ = originalHTTPValue(t, f, "GET", "/aws/accounts/"+id+bad, "")

		// source-assert: 26
		if st != 400 {
			t.Fatal("source bad metrics vector")
		}
	}

	// source-assert: 27
	if cwCalls() != 1 {
		t.Fatal("validation before CLI")
	}
	grantUser(t, f, "aws", "aws_sqs")
	resourceUser(t, f, id, []string{"discover", "metrics"}, nil)
	f.actor = &f.user
	st, v := originalHTTPObject(t, f, "GET", "/aws/accounts/"+id+"/metrics?namespace=AWS/EC2&dim_value=i-0abc123456789def0", "")

	// source-assert: 28
	if st != 403 {
		t.Fatal("namespace page gate")
	}

	// source-assert: 29
	if !strings.Contains(v["message"].(string), "aws_ec2:View") {
		t.Fatal("missing permission diagnostic")
	}
	st, _ = originalHTTPValue(t, f, "GET", uri, "")

	// source-assert: 30
	if st != 200 {
		t.Fatal("permitted namespace status")
	}

}
