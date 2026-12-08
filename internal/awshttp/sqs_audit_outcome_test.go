package awshttp

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"otto/internal/aws"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestAWSHTTPSourceSQSAuditServiceOutcomes(t *testing.T) {
	var bin string
	prepared := 0
	f := setupWithAWS(t, func(o *aws.Options) {
		o.Binary = func() (string, error) {
			prepared++
			if bin == "" {
				return "", errors.New("SQS recorder has not been bound")
			}
			return bin, nil
		}
	})
	bin = filepath.Join(f.dir, "aws")
	const recorder = `#!/bin/sh
case "$*" in
  'sqs send-message --queue-url https://fixture.invalid/orders --message-body fixture-body --output json') printf '%s\n' send >> "${0%/*}/sqs-outcome.log"; printf '{"MessageId":"fixture-message"}' ;;
  'sqs delete-message --queue-url https://fixture.invalid/orders --receipt-handle fixture-receipt --output json') printf '%s\n' delete >> "${0%/*}/sqs-outcome.log"; printf '{}' ;;
  'sqs purge-queue --queue-url https://fixture.invalid/orders --output json') printf '%s\n' purge >> "${0%/*}/sqs-outcome.log"; printf '{}' ;;
  'sqs start-message-move-task --source-arn arn:aws:sqs:us-east-1:000000000000:orders --destination-arn arn:aws:sqs:us-east-1:000000000000:destination --output json') printf '%s\n' redrive >> "${0%/*}/sqs-outcome.log"; printf '{"TaskHandle":"fixture-task"}' ;;
  *) printf '%s\n' unexpected >> "${0%/*}/sqs-outcome.log"; exit 1 ;;
esac
`
	if err := os.WriteFile(bin, []byte(recorder), 0700); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	grantUser(t, f, "aws", "aws_sqs")
	savedAccount := func(name string, operations ...string) string {
		t.Helper()
		row, err := f.svc.Repo.Create(ctx, aws.NewAccount{
			Name: name, AuthMode: string(aws.Profile), Environment: "dev",
			Region: "us-east-1", Params: []byte("{}"), CreatedBy: &f.root.ID,
		})
		if err != nil {
			t.Fatal(err)
		}
		if row.Profile != nil || row.SecretRef != nil {
			t.Fatal("recorder account must be credentialless")
		}
		resourceUser(t, f, row.ID, append([]string{"discover"}, operations...), nil)
		return row.ID
	}
	account := savedAccount("fixture-authorized", "sqs_send", "sqs_delete", "sqs_purge", "sqs_redrive")
	denied := savedAccount("fixture-discover-only")
	f.actor = &f.user

	dispatch := func(t *testing.T) string {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(f.dir, "sqs-outcome.log"))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		return string(b)
	}
	auditCount := func(t *testing.T) int {
		t.Helper()
		var n int
		err := f.store.Reader.QueryRowContext(ctx, "SELECT count(*) FROM audit_log WHERE action LIKE 'aws.sqs.%'").Scan(&n)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}

	const url = "https://fixture.invalid/orders"
	const source = "arn:aws:sqs:us-east-1:000000000000:orders"
	const destination = "arn:aws:sqs:us-east-1:000000000000:destination"
	for _, tc := range []struct {
		name, id, path, body      string
		status                    int
		response, call, action    string
		target                    string
		detail                    map[string]any
	}{
		{"typed body", account, "purge", `{"url":"https://fixture.invalid/orders"}`, 422, "confirm_name", "", "", "", nil},
		{"account policy", denied, "purge", `{"url":"https://fixture.invalid/orders","confirm_name":"orders"}`, 403, "AWS account does not allow sqs_purge", "", "", "", nil},
		{"purge service refusal", account, "purge", `{"url":"https://fixture.invalid/orders","confirm_name":"fixture-wrong"}`, 400, "confirm_name must equal the queue name 'orders'", "", "purge", url, map[string]any{"ok": false, "error": "invalid"}},
		{"send service refusal", account, "send", `{"url":"https://fixture.invalid/orders","body":""}`, 400, "message body must be", "", "send", url, map[string]any{"ok": false, "error": "invalid", "message_id": nil, "bytes": float64(0)}},
		{"delete service refusal", account, "delete-message", `{"url":"https://fixture.invalid/orders","receipt_handle":""}`, 400, "receipt_handle is required", "", "delete_message", url, map[string]any{"ok": false, "error": "invalid"}},
		{"redrive service refusal", account, "redrive", `{"source_arn":"arn:aws:sqs:us-east-1:000000000000:orders","destination_arn":"fixture-unstructured"}`, 400, "invalid ARN", "", "redrive", source, map[string]any{"ok": false, "error": "invalid", "destination_arn": "[redacted]", "task_handle": nil}},
		{"unsafe audit target", account, "send", `{"url":"https://fixture.invalid/orders?fixture-query-marker=x","body":""}`, 400, "message body must be", "", "send", "[redacted]", map[string]any{"ok": false, "error": "invalid", "message_id": nil, "bytes": float64(0)}},
		{"send success", account, "send", `{"url":"https://fixture.invalid/orders","body":"fixture-body"}`, 200, `"message_id":"fixture-message"`, "send\n", "send", url, map[string]any{"ok": true, "message_id": "fixture-message", "bytes": float64(len("fixture-body"))}},
		{"delete success", account, "delete-message", `{"url":"https://fixture.invalid/orders","receipt_handle":"fixture-receipt"}`, 204, "", "delete\n", "delete_message", url, map[string]any{"ok": true}},
		{"purge success", account, "purge", `{"url":"https://fixture.invalid/orders","confirm_name":"orders"}`, 204, "", "purge\n", "purge", url, map[string]any{"ok": true}},
		{"redrive success", account, "redrive", `{"source_arn":"arn:aws:sqs:us-east-1:000000000000:orders","destination_arn":"arn:aws:sqs:us-east-1:000000000000:destination"}`, 200, `"task_handle":"fixture-task"`, "redrive\n", "redrive", source, map[string]any{"ok": true, "destination_arn": destination, "task_handle": "fixture-task"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls, prep, count := dispatch(t), prepared, auditCount(t)
			w := f.call(http.MethodPost, "/aws/accounts/"+tc.id+"/sqs/queues/"+tc.path, tc.body)
			if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.response) || (w.Code == 204 && w.Body.Len() != 0) {
				t.Fatalf("ordinary response mismatch: status=%d, body=%s", w.Code, w.Body.String())
			}
			wantPrep := prep
			if tc.call != "" {
				wantPrep++
			}
			if dispatch(t) != calls+tc.call || prepared != wantPrep {
				t.Fatal("unexpected supplier preparation or recorder dispatch")
			}
			delta := auditCount(t) - count
			if tc.detail == nil {
				if delta != 0 {
					t.Fatal("pre-admission request wrote an SQS audit outcome")
				}
				return
			}
			if delta != 1 {
				t.Fatalf("authorized SQS service result audit delta=%d, want 1", delta)
			}
			var actor, action, target, raw string
			var ip sql.NullString
			err := f.store.Reader.QueryRowContext(ctx, `SELECT user_id, action, target, detail, ip FROM audit_log
				WHERE action LIKE 'aws.sqs.%' ORDER BY rowid DESC LIMIT 1`).Scan(&actor, &action, &target, &raw, &ip)
			if err != nil {
				t.Fatal(err)
			}
			if actor != f.user.ID || action != "aws.sqs."+tc.action || target != tc.target || ip.Valid {
				t.Fatal("unexpected SQS outcome actor, action, target, or IP")
			}
			var got map[string]any
			if err := json.Unmarshal([]byte(raw), &got); err != nil {
				t.Fatal(err)
			}
			tc.detail["account_id"] = tc.id
			if !reflect.DeepEqual(got, tc.detail) {
				t.Fatal("persisted SQS outcome shape differed")
			}
		})
	}
}
