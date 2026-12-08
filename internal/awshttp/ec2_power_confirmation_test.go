package awshttp

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/aws"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestAWSHTTPSourceEC2PowerPersonConfirmationBeforeSupplier(t *testing.T) {
	ctx := context.Background()
	const instance = "i-0abcf123"
	const confirmation = `{"confirm_id":"i-0abcf123"}`
	bin := filepath.Join(t.TempDir(), "ec2-power-fixture")
	const shell = `#!/bin/sh
case "$*" in
  'configure export-credentials --profile ec2-power-fixture --format process')
    printf '%s\n' '{}'
    exit 0
    ;;
esac
printf '%s\n' "$*" >> "$0.calls" || exit 10
case "$*" in
  'ec2 start-instances --instance-ids i-0abcf123 --output json')
    printf '%s\n' '{"StartingInstances":[{"PreviousState":{"Name":"stopped"},"CurrentState":{"Name":"pending"}}]}'
    ;;
  'ec2 stop-instances --instance-ids i-0abcf123 --output json')
    printf '%s\n' '{"StoppingInstances":[{"PreviousState":{"Name":"running"},"CurrentState":{"Name":"stopping"}}]}'
    ;;
  'ec2 describe-instances --instance-ids i-0abcf123 --output json')
    printf '%s\n' '{"Reservations":[{"Instances":[{"InstanceId":"i-0abcf123","State":{"Name":"running"}}]}]}'
    ;;
  'ec2 reboot-instances --instance-ids i-0abcf123 --output json')
    printf '%s\n' '{}'
    ;;
  *) exit 11 ;;
esac
`
	if err := os.WriteFile(bin, []byte(shell), 0700); err != nil {
		t.Fatal(err)
	}
	binaryCalls := 0
	f := setupWithAWS(t, func(o *aws.Options) {
		o.Binary = func() (string, error) {
			binaryCalls++
			return bin, nil
		}
	})
	trace := func(t *testing.T) []string {
		t.Helper()
		raw, err := os.ReadFile(bin + ".calls")
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			t.Fatal(err)
		}
		return strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
	}
	f.actor = &f.user
	grantUser(t, f, "aws", "aws_ec2")
	resolve := f.resolve
	var agent bool
	f.resolve = func(r *http.Request) (auth.Context, error) {
		a, err := resolve(r)
		if agent {
			session := "fixture-managed-session"
			a.ManagedSessionID = &session
		}
		return a, err
	}
	profile := "ec2-power-fixture"
	create := func(environment aws.Environment) aws.AccountRow {
		t.Helper()
		row, err := f.svc.Repo.Create(ctx, aws.NewAccount{
			Name: "Power fixture " + string(environment), AuthMode: string(aws.Profile), Profile: &profile,
			Region: "eu-west-1", Params: json.RawMessage("{}"), Environment: environment, CreatedBy: &f.root.ID,
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := aws.InitializeAccess(ctx, f.store, f.root, row.ID); err != nil || row.Environment != environment {
			t.Fatalf("fixture policy or saved environment: %v", err)
		}
		return row
	}
	type scenario struct {
		name, verb, body string
		row              aws.AccountRow
		agent            bool
		status           int
		detail           string
		previous, next   string
		trace            []string
	}
	check := func(t *testing.T, c scenario) {
		t.Helper()
		agent = c.agent
		beforeBinary := binaryCalls
		beforeTrace := trace(t)
		key := "aws.ec2." + c.verb
		var beforeAudit int
		if err := f.store.Reader.QueryRowContext(ctx, `SELECT count(*) FROM audit_log WHERE user_id=? AND action=? AND target=?`,
			f.user.ID, key, instance).Scan(&beforeAudit); err != nil {
			t.Fatal(err)
		}
		w := f.call(http.MethodPost, "/aws/accounts/"+c.row.ID+"/ec2/instances/"+instance+"/"+c.verb, c.body)
		afterTrace := trace(t)
		if len(afterTrace) < len(beforeTrace) || !slices.Equal(afterTrace[:len(beforeTrace)], beforeTrace) {
			t.Fatal("recorder history changed")
		}
		delta := afterTrace[len(beforeTrace):]
		if w.Code != c.status || !strings.Contains(w.Body.String(), c.detail) || !slices.Equal(delta, c.trace) {
			t.Fatalf("power result %d %s with recorder %v, want %d %q and recorder %v",
				w.Code, w.Body, delta, c.status, c.detail, c.trace)
		}
		var afterAudit int
		if err := f.store.Reader.QueryRowContext(ctx, `SELECT count(*) FROM audit_log WHERE user_id=? AND action=? AND target=?`,
			f.user.ID, key, instance).Scan(&afterAudit); err != nil {
			t.Fatal(err)
		}
		if c.status != http.StatusOK {
			if binaryCalls != beforeBinary || afterAudit != beforeAudit {
				t.Fatal("power refusal reached supplier setup or success audit")
			}
			return
		}
		var got struct {
			Previous string `json:"previous_state"`
			Current  string `json:"current_state"`
		}
		if json.Unmarshal(w.Body.Bytes(), &got) != nil || got.Previous != c.previous || got.Current != c.next ||
			afterAudit != beforeAudit+1 {
			t.Fatalf("unexpected recorded transition or audit %d -> %d: %s", beforeAudit, afterAudit, w.Body)
		}
		var detail string
		if err := f.store.Reader.QueryRowContext(ctx, `SELECT detail FROM audit_log WHERE user_id=? AND action=? AND target=? ORDER BY rowid DESC LIMIT 1`,
			f.user.ID, key, instance).Scan(&detail); err != nil || !strings.Contains(detail, `"account_id":"`+c.row.ID+`"`) {
			t.Fatalf("success did not audit the saved account: %s %v", detail, err)
		}
	}

	dev, prod := create("dev"), create("prod")
	resourceUser(t, f, dev.ID, []string{"discover"}, nil)
	if !t.Run("account-operation-denial-before-supplier", func(t *testing.T) {
		check(t, scenario{row: dev, verb: "stop", body: confirmation, status: 403, detail: "does not allow ec2_stop"})
	}) {
		return
	}
	repo := access.NewResourceAccessRepo(f.store)
	for _, row := range []aws.AccountRow{dev, prod} {
		policy, err := repo.GetPolicy(ctx, access.AWSAccount, row.ID)
		if err != nil {
			t.Fatal(err)
		}
		policy.Rules = append(policy.Rules, access.AccessRule{ID: "fixture-power", SubjectKind: access.SubjectUser,
			SubjectID: f.user.ID, Effect: access.Allow, Operations: []string{"discover", "ec2_start", "ec2_stop", "ec2_reboot"}})
		if _, err := repo.PutPolicy(ctx, policy, policy.Revision, access.AccessActor{RealUserID: f.root.ID}); err != nil {
			t.Fatal(err)
		}
	}
	cases := []scenario{
		{name: "person-stop-missing-id", row: dev, verb: "stop", status: 400, detail: "confirm_id must equal"},
		{name: "agent-stop-typed-id", row: dev, verb: "stop", body: confirmation, agent: true, status: 403,
			detail: "an agent session's credential cannot confirm stop of instance " + instance},
		{name: "person-reboot-wrong-id", row: prod, verb: "reboot", body: `{"confirm_id":"i-0abcf124"}`,
			status: 400, detail: "confirm_id must equal"},
		{name: "agent-reboot-missing-id", row: prod, verb: "reboot", body: "{}", agent: true, status: 400,
			detail: "confirm_id must equal"},
		{name: "agent-reboot-typed-id", row: prod, verb: "reboot", body: confirmation, agent: true, status: 403,
			detail: "an agent session's credential cannot confirm reboot of instance " + instance},
		{name: "person-stop-confirmed", row: dev, verb: "stop", body: confirmation, status: 200,
			previous: "running", next: "stopping", trace: []string{"ec2 stop-instances --instance-ids " + instance + " --output json"}},
		{name: "person-reboot-confirmed", row: prod, verb: "reboot", body: confirmation, status: 200,
			previous: "running", next: "running", trace: []string{"ec2 describe-instances --instance-ids " + instance + " --output json",
				"ec2 reboot-instances --instance-ids " + instance + " --output json"}},
		{name: "agent-start-remains-unconfirmed", row: prod, verb: "start", agent: true, status: 200,
			previous: "stopped", next: "pending", trace: []string{"ec2 start-instances --instance-ids " + instance + " --output json"}},
	}
	for _, c := range cases {
		if !t.Run(c.name, func(t *testing.T) { check(t, c) }) {
			return
		}
	}
}
