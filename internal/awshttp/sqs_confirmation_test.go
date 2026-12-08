package awshttp

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"otto/internal/auth"
	"otto/internal/aws"
	"path/filepath"
	"strings"
	"testing"
)

func TestAWSHTTPSourceSQSDestructiveConfirmations(t *testing.T) {
	f := setup(t)
	bin := filepath.Join(f.dir, "aws")
	dispatch := filepath.Join(f.dir, "sqs-dispatch.log")
	// The executable is only a closed recorder. It never consults the environment
	// or passes these arguments on to another program.
	script := `#!/bin/sh
printf '%s\n' "$*" >> "${0%/*}/sqs-dispatch.log"
case "$*" in
  'sqs delete-message --queue-url https://fixture.invalid/orders --receipt-handle fixture-receipt --output json') printf '{}' ;;
  'sqs purge-queue --queue-url https://fixture.invalid/orders --output json') printf '{}' ;;
  'sqs start-message-move-task --source-arn arn:aws:sqs:us-east-1:000000000000:orders --destination-arn arn:aws:sqs:us-east-1:000000000000:destination --output json') printf '{"TaskHandle":"fixture-task"}' ;;
  *) exit 1 ;;
esac
`
	if e := os.WriteFile(bin, []byte(script), 0700); e != nil {
		t.Fatal(e)
	}

	ctx := context.Background()
	grantUser(t, f, "aws", "aws_sqs")
	newAccount := func(env aws.Environment, ops ...string) string {
		t.Helper()
		// No profile name, secret reference, endpoint, or role. Creating the row
		// through the repository also avoids the setup-time identity probe.
		row, e := f.svc.Repo.Create(ctx, aws.NewAccount{
			Name: string(env), AuthMode: string(aws.Profile), Environment: env,
			Region: "us-east-1", Params: []byte("{}"), CreatedBy: &f.root.ID,
		})
		if e != nil {
			t.Fatal(e)
		}
		if row.Profile != nil || row.SecretRef != nil || row.Environment != env {
			t.Fatal("incorrect credentialless saved account / environment")
		}
		resourceUser(t, f, row.ID, append([]string{"discover"}, ops...), nil)
		return "/aws/accounts/" + row.ID + "/sqs/queues/"
	}
	operations := []string{"sqs_delete", "sqs_redrive", "sqs_purge"}
	prod := newAccount("prod", operations...)
	dev := newAccount("dev", operations...)
	discoverOnly := newAccount("prod")
	f.actor = &f.user
	resolver := f.resolve
	var caller string
	f.resolve = func(r *http.Request) (auth.Context, error) {
		a, e := resolver(r)
		switch caller {
		case "managed":
			s := "fixture-managed"
			a.ManagedSessionID = &s
		case "mcp":
			s := "fixture-mcp"
			a.MCPSessionID = &s
		}
		return a, e
	}

	readDispatch := func(t *testing.T) string {
		t.Helper()
		log, e := os.ReadFile(dispatch)
		if e != nil && !errors.Is(e, os.ErrNotExist) {
			t.Fatal(e)
		}
		return string(log)
	}
	const deleteBody = `{"url":"https://fixture.invalid/orders","receipt_handle":"fixture-receipt"%s}`
	const redriveBody = `{"source_arn":"arn:aws:sqs:us-east-1:000000000000:orders","destination_arn":"arn:aws:sqs:us-east-1:000000000000:destination"%s}`
	const purgeBody = `{"url":"https://fixture.invalid/orders","confirm_name":%q}`
	const plain = `,"confirm_name":"orders"`
	const trimmed = `,"confirm_name":" orders "`
	const wrong = `,"confirm_name":"destination"`
	const null = `,"confirm_name":null`
	const typed = `,"confirm_name":7`
	const badName = "confirm_name must equal the queue name 'orders'"
	const person = "an agent session's credential cannot confirm"
	const deleteCall = "sqs delete-message --queue-url https://fixture.invalid/orders --receipt-handle fixture-receipt --output json\n"
	const redriveCall = "sqs start-message-move-task --source-arn arn:aws:sqs:us-east-1:000000000000:orders --destination-arn arn:aws:sqs:us-east-1:000000000000:destination --output json\n"
	const purgeCall = "sqs purge-queue --queue-url https://fixture.invalid/orders --output json\n"

	for _, tc := range []struct {
		name, actor, path, body string
		status                  int
		response, dispatch     string
	}{
		{"prod delete missing", "", prod + "delete-message", fmt.Sprintf(deleteBody, ""), 400, badName, ""},
		{"prod delete null", "", prod + "delete-message", fmt.Sprintf(deleteBody, null), 400, badName, ""},
		{"prod delete wrong type", "", prod + "delete-message", fmt.Sprintf(deleteBody, typed), 422, "confirm_name", ""},
		{"prod delete wrong precedes actor", "managed", prod + "delete-message", fmt.Sprintf(deleteBody, wrong), 400, badName, ""},
		{"prod delete agent", "managed", prod + "delete-message", fmt.Sprintf(deleteBody, plain), 403, person, ""},
		{"prod delete person", "", prod + "delete-message", fmt.Sprintf(deleteBody, trimmed), 204, "", deleteCall},
		{"prod redrive missing", "", prod + "redrive", fmt.Sprintf(redriveBody, ""), 400, badName, ""},
		{"prod redrive destination name refused", "", prod + "redrive", fmt.Sprintf(redriveBody, wrong), 400, badName, ""},
		{"prod redrive agent", "mcp", prod + "redrive", fmt.Sprintf(redriveBody, plain), 403, person, ""},
		{"prod redrive person", "", prod + "redrive", fmt.Sprintf(redriveBody, trimmed), 200, `"task_handle":"fixture-task"`, redriveCall},
		{"dev delete agent without confirmation", "managed", dev + "delete-message", fmt.Sprintf(deleteBody, ""), 204, "", deleteCall},
		{"dev redrive agent without confirmation", "mcp", dev + "redrive", fmt.Sprintf(redriveBody, ""), 200, `"task_handle":"fixture-task"`, redriveCall},
		{"dev purge missing wire field", "", dev + "purge", `{"url":"https://fixture.invalid/orders"}`, 422, "confirm_name", ""},
		{"dev purge agent", "managed", dev + "purge", fmt.Sprintf(purgeBody, "orders"), 403, person, ""},
		{"prod purge agent", "mcp", prod + "purge", fmt.Sprintf(purgeBody, "orders"), 403, person, ""},
		{"dev purge keeps exact name", "", dev + "purge", fmt.Sprintf(purgeBody, " orders "), 400, badName, ""},
		{"dev purge person", "", dev + "purge", fmt.Sprintf(purgeBody, "orders"), 204, "", purgeCall},
		{"prod purge person", "", prod + "purge", fmt.Sprintf(purgeBody, "orders"), 204, "", purgeCall},
		{"account operation refused first", "", discoverOnly + "delete-message", fmt.Sprintf(deleteBody, ""), 403, "AWS account does not allow sqs_delete", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			caller = tc.actor
			before := readDispatch(t)
			w := f.call(http.MethodPost, tc.path, tc.body)
			if after := readDispatch(t); after != before+tc.dispatch {
				t.Errorf("unexpected supplier dispatch for status %d", w.Code)
			}
			if w.Code != tc.status || (tc.response != "" && !strings.Contains(w.Body.String(), tc.response)) {
				t.Errorf("status=%d want=%d body=%s", w.Code, tc.status, w.Body.String())
			}
			if w.Code == 204 && w.Body.Len() != 0 {
				t.Error("204 carries a payload")
			}
		})
	}
}
