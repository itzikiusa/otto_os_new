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

func TestAWSHTTPSourcePeekReceiveGrantAndPinnedZeroVisibility(t *testing.T) {
	f := setup(t)
	id := f.create(t)
	ctx := context.Background()
	if e := f.store.WithWrite(ctx, func(tx *sql.Tx) error {
		for _, feature := range []string{"aws", "aws_sqs"} {
			if _, e := tx.Exec("INSERT INTO user_feature_grants(user_id,feature,capability) VALUES(?,?,?)", f.user.ID, feature, "view"); e != nil {
				return e
			}
		}
		return nil
	}); e != nil {
		t.Fatal(e)
	}
	repo := access.NewResourceAccessRepo(f.store)
	policy, e := repo.GetPolicy(ctx, access.AWSAccount, id)
	if e != nil {
		t.Fatal(e)
	}
	policy.Rules = append(policy.Rules, access.AccessRule{ID: "peek-only", SubjectKind: access.SubjectUser, SubjectID: f.user.ID, Effect: access.Allow, Operations: []string{"discover", "sqs_receive"}, GrantableOperations: []string{}})
	if _, e := repo.PutPolicy(ctx, policy, policy.Revision, access.AccessActor{RealUserID: f.root.ID}); e != nil {
		t.Fatal(e)
	}
	f.actor = &f.user
	base := "/aws/accounts/" + id + "/sqs/queues"
	w := f.call("POST", base+"/peek", `{"url":"https://private/orders","visibility_timeout":43200,"max":99}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "m-1") {
		t.Fatal(w.Code, w.Body.String())
	}
	calls, e := os.ReadFile(filepath.Join(f.dir, "calls.log"))
	if e != nil || !strings.Contains(string(calls), "--visibility-timeout 0") || strings.Contains(string(calls), "--visibility-timeout 43200") {
		t.Fatal(string(calls), e)
	}
	before := append([]byte{}, calls...)
	w = f.call("POST", base+"/send", `{"url":"https://private/orders","body":"blocked"}`)
	if w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
	after, _ := os.ReadFile(filepath.Join(f.dir, "calls.log"))
	if !bytes.Equal(before, after) {
		t.Fatal("denied publish invoked AWS")
	}
}
func TestAWSHTTPSourceSQSBindingsAndAuditRows(t *testing.T) {
	f := setup(t)
	id := f.create(t)
	bin := filepath.Join(f.dir, "aws")
	raw, e := os.ReadFile(bin)
	if e != nil {
		t.Fatal(e)
	}
	raw = bytes.Replace(raw, []byte("  *)"), []byte(`  "sqs get-queue-attributes") echo '{"Attributes":{"ApproximateNumberOfMessages":"2"}}'; exit 0;;
  "sqs send-message") echo '{"MessageId":"sent"}'; exit 0;;
  "sqs delete-message"|"sqs purge-queue") echo '{}';exit 0;;
  "sqs start-message-move-task") echo '{"TaskHandle":"task"}';exit 0;;
  *)`), 1)
	if e = os.WriteFile(bin, raw, 0700); e != nil {
		t.Fatal(e)
	}
	base := "/aws/accounts/" + id + "/sqs/queues"
	for _, path := range []string{base, base + "/attributes?url=https%3A%2F%2Fprivate%2Forders"} {
		w := f.call("GET", path, "")
		if w.Code != 200 {
			t.Fatal(path, w.Code, w.Body.String())
		}
	}
	for _, tc := range []struct {
		path, body string
		status     int
	}{{"send", `{"url":"https://private/orders","body":"hello"}`, 200}, {"delete-message", `{"url":"https://private/orders","receipt_handle":"r"}`, 204}, {"purge", `{"url":"https://private/orders","confirm_name":"orders"}`, 204}, {"redrive", `{"source_arn":"arn:source"}`, 200}} {
		w := f.call("POST", base+"/"+tc.path, tc.body)
		if w.Code != tc.status {
			t.Fatal(tc.path, w.Code, w.Body.String())
		}
	}
	var count int
	if e := f.store.Reader.QueryRow("SELECT count(*) FROM audit_log WHERE action LIKE 'aws.sqs.%'").Scan(&count); e != nil || count != 4 {
		t.Fatal(count, e)
	}
}
