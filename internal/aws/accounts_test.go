package aws

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"otto/internal/connectionsrepo"
	"otto/internal/core"
	"otto/internal/state"
)

func accountStore(t *testing.T) (*AccountRepo, *state.Store) {
	t.Helper()
	s, e := featureTemplate.Clone(context.Background(), t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { s.Close() })
	return NewAccountRepo(s), s
}
func TestAccountRepoSourceCRUDAndNullableAtomicPatch(t *testing.T) {
	r, _ := accountStore(t)
	ctx := context.Background()
	a, e := r.Create(ctx, NewAccount{Name: "prod", AuthMode: "profile", Profile: ptr("prod-sso"), Region: "eu-west-1", Params: json.RawMessage(`{"color":"#f00"}`), Environment: connectionsrepo.Prod})
	if e != nil {
		t.Fatal(e)
	}
	if a.AuthMode != "profile" || a.Profile == nil || *a.Profile != "prod-sso" || a.Environment != connectionsrepo.Prod || a.Identity != nil {
		t.Fatalf("source account %+v", a)
	}
	if e := r.SetIdentity(ctx, a.ID, json.RawMessage(`{"account":"123456789012"}`)); e != nil {
		t.Fatal(e)
	}
	if e := r.SetPermissions(ctx, a.ID, json.RawMessage(`{"s3":"allowed"}`)); e != nil {
		t.Fatal(e)
	}
	a, e = r.Get(ctx, a.ID)
	if e != nil || a.Identity == nil || a.PermissionsCheckedAt == nil {
		t.Fatal(a, e)
	}
	updated, e := r.Update(ctx, a.ID, AccountPatch{Name: ptr("prod2"), Region: ptr("us-west-2"), Profile: NullableString{Set: true, Value: nil}, SecretRef: NullableString{Set: true, Value: ptr("aws-x")}, Environment: ptr(connectionsrepo.Staging)})
	if e != nil || updated.Name != "prod2" || updated.Profile != nil || updated.SecretRef == nil || *updated.SecretRef != "aws-x" || updated.Environment != connectionsrepo.Staging || updated.UpdatedAt.Before(a.UpdatedAt) {
		t.Fatal(updated, e)
	}
	list, e := r.List(ctx)
	if e != nil || len(list) != 1 {
		t.Fatal(list, e)
	}
	if e := r.Delete(ctx, a.ID); e != nil {
		t.Fatal(e)
	}
	for _, e := range []error{func() error { _, e := r.Get(ctx, a.ID); return e }(), r.Delete(ctx, a.ID), func() error { _, e := r.Update(ctx, a.ID, AccountPatch{}); return e }()} {
		var typed core.Error
		if !errors.As(e, &typed) || typed.Kind != core.NotFound || typed.Detail != "aws account" {
			t.Fatalf("source missing-row error %v", e)
		}
	}
}
func TestAccountListSkipsUnparseableRowsAndChronoLeapSurvives(t *testing.T) {
	r, s := accountStore(t)
	ctx := context.Background()
	good, e := r.Create(ctx, NewAccount{Name: "z-good", AuthMode: "profile", Region: "eu-west-1", Params: json.RawMessage(`{}`), Environment: connectionsrepo.Dev})
	if e != nil {
		t.Fatal(e)
	}
	bad, e := r.Create(ctx, NewAccount{Name: "a-bad", AuthMode: "profile", Region: "eu-west-1", Params: json.RawMessage(`{}`), Environment: connectionsrepo.Dev})
	if e != nil {
		t.Fatal(e)
	}
	e = s.WithWrite(ctx, func(tx *sql.Tx) error {
		if _, e := tx.Exec("UPDATE aws_accounts SET created_at=? WHERE id=?", "2016-12-31T23:59:60.12+00:00", good.ID); e != nil {
			return e
		}
		_, e := tx.Exec("UPDATE aws_accounts SET identity_json=? WHERE id=?", "invalid JSON", bad.ID)
		return e
	})
	if e != nil {
		t.Fatal(e)
	}
	rows, e := r.List(ctx)
	if e != nil || len(rows) != 1 || rows[0].ID != good.ID || !rows[0].CreatedAt.LeapSecond() {
		t.Fatal(rows, e)
	}
	if _, e := r.Get(ctx, bad.ID); e == nil || !strings.Contains(e.Error(), "bad json column") {
		t.Fatal(e)
	}
}
func TestSourceAccountDTOOmitsSecretsAndRedactsDiscoveryConfiguration(t *testing.T) {
	r, _ := accountStore(t)
	a, e := r.Create(context.Background(), NewAccount{Name: "n", AuthMode: "access_keys", Profile: ptr("p"), Region: "us-east-1", SecretRef: ptr("aws-private-reference"), Params: json.RawMessage(`{"access_key_id":"AKIAX","color":"#0f0","role_arn":"arn:aws:iam::1:role/x","endpoint_url":"http://localhost:4566"}`), Environment: connectionsrepo.Dev, CreatedBy: nil})
	if e != nil {
		t.Fatal(e)
	}
	dto := AccountFromRow(a)
	raw, e := json.Marshal(dto)
	if e != nil {
		t.Fatal(e)
	}
	var data map[string]any
	_ = json.Unmarshal(raw, &data)
	if data["auth_mode"] != "access_keys" || data["access_key_id"] != "AKIAX" || data["color"] != "#0f0" || data["endpoint_url"] != "http://localhost:4566" || strings.Contains(string(raw), "secret_ref") || strings.Contains(string(raw), "secret_access_key") {
		t.Fatal("public account DTO mismatch or secret reference leak")
	}
	dto.RedactConfiguration()
	raw, e = json.Marshal(dto)
	if e != nil {
		t.Fatal(e)
	}
	_ = json.Unmarshal(raw, &data)
	var fresh map[string]any
	_ = json.Unmarshal(raw, &fresh)
	for _, key := range []string{"access_key_id", "role_arn", "endpoint_url", "identity", "permissions"} {
		if _, ok := fresh[key]; ok {
			t.Fatal("redacted configuration exposed", key)
		}
	}
	if fresh["profile"] != nil || fresh["created_by"] != nil || fresh["color"] != "#0f0" {
		t.Fatal(fresh)
	}
}

func TestSourceAccountHelpers(t *testing.T) {
	for _, test := range []struct{ input, want string }{{" http://localhost:4566/ ", "http://localhost:4566"}, {"https://vpce-0abc.s3.eu-west-1.vpce.amazonaws.com", "https://vpce-0abc.s3.eu-west-1.vpce.amazonaws.com"}, {"http://[::1]:4566", "http://[::1]:4566"}} {
		got, e := ValidateEndpointURL(test.input)
		if e != nil || got != test.want {
			t.Fatal(got, e)
		}
	}
	for _, input := range []string{"http://minio.internal:9000", "http://10.0.0.5:4566", "ws://localhost:4566", "file:///etc/passwd", "localhost:4566", "http://localhost:4566 --debug", ""} {
		if _, e := ValidateEndpointURL(input); e == nil {
			t.Fatal("endpoint accepted", input)
		}
	}
	i := ParseIdentity(map[string]any{"UserId": "AROAEXAMPLE:otto", "Account": "123456789012", "Arn": "arn:aws:sts::123456789012:assumed-role/Dev/otto"})
	if i == nil || i.Account != "123456789012" || !strings.HasSuffix(i.ARN, "/otto") {
		t.Fatal(i)
	}
	c := ParseAssumed(map[string]any{"Credentials": map[string]any{"AccessKeyId": "ASIAEXAMPLE", "SecretAccessKey": "s", "SessionToken": "t"}})
	if c == nil || c.AccessKeyID != "ASIAEXAMPLE" || c.SessionToken == nil || *c.SessionToken != "t" || ParseAssumed(map[string]any{}) != nil {
		t.Fatal(c)
	}
	for _, test := range []struct{ args, want []string }{{[]string{"sqs", "list-queues"}, []string{"sqs", "list-queues", "--output", "json"}}, {[]string{"s3", "cp", "s3://b/k", "-"}, []string{"s3", "cp", "s3://b/k", "-"}}, {[]string{"ec2", "describe-instances", "--output", "json"}, []string{"ec2", "describe-instances", "--output", "json"}}} {
		if got := WithJSONOutput(test.args); !reflect.DeepEqual(got, test.want) {
			t.Fatal(got)
		}
	}
}
func ptr[T any](v T) *T { return &v }

func TestSourceAccountSerdeIgnoresSessionAndRequiresCoreFields(t *testing.T) {
	raw := []byte(`{"id":"a","name":"a","auth_mode":"profile","region":"us-east-1","environment":"dev","created_at":"2020-01-01T00:00:00Z","updated_at":"2020-01-01T00:00:00Z","session":{"invalid":"ignored"}}`)
	var a Account
	if e := json.Unmarshal(raw, &a); e != nil {
		t.Fatal(e)
	}
	if a.Session != nil {
		t.Fatal("source skips session deserialization", a.Session)
	}
	var fields map[string]json.RawMessage
	if e := json.Unmarshal(raw, &fields); e != nil {
		t.Fatal(e)
	}
	for _, name := range []string{"id", "name", "auth_mode", "region", "environment", "created_at", "updated_at"} {
		copyFields := map[string]json.RawMessage{}
		for k, v := range fields {
			copyFields[k] = v
		}
		delete(copyFields, name)
		b, _ := json.Marshal(copyFields)
		if e := json.Unmarshal(b, &a); e == nil {
			t.Fatal("missing required field accepted", name)
		}
	}
	for _, name := range []string{"profile", "created_by", "last_used_at"} {
		fields[name] = json.RawMessage(`null`)
	}
	b, _ := json.Marshal(fields)
	if e := json.Unmarshal(b, &a); e != nil {
		t.Fatal("optional null rejected", e)
	}
	if _, e := json.Marshal(AuthMode("invented")); e == nil {
		t.Fatal("invalid enum emitted")
	}
}
