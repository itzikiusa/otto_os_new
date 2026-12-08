package aws

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"otto/internal/access"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"otto/internal/events"
	"otto/internal/identity"
	"otto/internal/pty"
	"otto/internal/secrets"
	"otto/internal/sessionmodel"
)

func serviceFixture(t *testing.T) (*Service, identity.User, *secrets.FileStore, *events.Subscription) {
	t.Helper()
	_, store := accountStore(t)
	root, e := identity.New(store).Create(context.Background(), "aws-root", "x", "root", true)
	if e != nil {
		t.Fatal(e)
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "aws")
	script := `#!/bin/sh
case "$1 $2" in
 "sts get-caller-identity") printf '{"Account":"123456789012","Arn":"arn:aws:iam::123456789012:user/private-fixture","UserId":"u"}' ;;
 "configure export-credentials") printf '{"AccessKeyId":"EXPORTED","SecretAccessKey":"export-secret","SessionToken":"export-token"}' ;;
 "sts assume-role") printf '{"Credentials":{"AccessKeyId":"ASSUMED","SecretAccessKey":"assume-secret","SessionToken":"assume-token"}}' ;;
 *) printf '{}';;
esac
`
	if e := os.WriteFile(bin, []byte(script), 0700); e != nil {
		t.Fatal(e)
	}
	bus, e := events.NewBus(32)
	if e != nil {
		t.Fatal(e)
	}
	sub := bus.Subscribe()
	t.Cleanup(sub.Close)
	secret := secrets.NewFileStore(t.TempDir())
	s, e := NewService(Options{Store: store, Secrets: secret, Events: bus, DataDir: dir, Binary: func() (string, error) { return bin, nil }, Runner: NewRunner([]string{"PATH=/usr/bin:/bin", "HOME=" + dir}), SpawnCommand: func(context.Context, string, string, string, pty.CommandSpec, string, json.RawMessage) (sessionmodel.Session, error) {
		return sessionmodel.Session{}, nil
	}})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(s.Close)
	return s, root, secret, sub
}
func TestSourceAWSServiceCreateSecretEnvironmentIdentityAndDelete(t *testing.T) {
	s, root, secret, sub := serviceFixture(t)
	ctx := context.Background()
	a, e := s.Create(ctx, root.ID, UpsertAccountRequest{Name: ptr(" fixture "), AuthMode: ptr(AccessKeys), AccessKeyID: ptr(" KEY "), SecretAccessKey: ptr(" private-secret "), SessionToken: ptr(" token "), EndpointURL: ptr("http://localhost:4566/")})
	if e != nil {
		t.Fatal(e)
	}
	if a.Name != "fixture" || a.Region != "us-east-1" || a.Identity == nil || a.Identity.Account != "123456789012" {
		t.Fatalf("account %+v", a)
	}
	row, e := s.Repo.Get(ctx, a.ID)
	if e != nil {
		t.Fatal(e)
	}
	if row.SecretRef == nil || *row.SecretRef != "aws-"+a.ID {
		t.Fatal(row.SecretRef)
	}
	raw, ok, e := secret.Get(*row.SecretRef)
	if e != nil || !ok || strings.Contains(string(row.Params), "private-secret") {
		t.Fatal(raw, ok, e)
	}
	var key map[string]any
	if e := json.Unmarshal([]byte(raw), &key); e != nil {
		t.Fatal(e)
	}
	if key["secret_access_key"] != "private-secret" || key["session_token"] != "token" {
		t.Fatal(key)
	}
	env, e := s.EnvFor(ctx, row, ptr(" eu-west-1 "))
	if e != nil {
		t.Fatal(e)
	}
	pairs := map[string]string{}
	for _, v := range env {
		pairs[v[0]] = v[1]
	}
	if pairs["AWS_ACCESS_KEY_ID"] != "KEY" || pairs["AWS_SECRET_ACCESS_KEY"] != "private-secret" || pairs["AWS_REGION"] != "eu-west-1" || pairs["AWS_ENDPOINT_URL"] != "http://localhost:4566" {
		t.Fatal(pairs)
	}
	ev, e := sub.TryRecv()
	if e != nil {
		t.Fatal(e)
	}
	if got, ok := ev.(events.AwsAccountUpdated); !ok || got.AccountID != a.ID || got.Deleted {
		t.Fatal(ev)
	}
	if e := s.Delete(ctx, a.ID); e != nil {
		t.Fatal(e)
	}
	if _, ok, e := secret.Get(*row.SecretRef); e != nil || ok {
		t.Fatal("secret retained", ok, e)
	}
	if _, e := s.Get(ctx, a.ID); e == nil {
		t.Fatal("deleted account remains")
	}
}
func TestSourceAWSServiceProfileExportAssumeSingleFlightAndLoginBoundary(t *testing.T) {
	s, root, _, _ := serviceFixture(t)
	ctx := context.Background()
	a, e := s.Create(ctx, root.ID, UpsertAccountRequest{Name: ptr("sso"), AuthMode: ptr(Profile), Profile: ptr("fixture-profile"), RoleARN: ptr("arn:aws:iam::123456789012:role/private")})
	if e != nil {
		t.Fatal(e)
	}
	row, e := s.Repo.Get(ctx, a.ID)
	if e != nil {
		t.Fatal(e)
	}
	before := s.runner.Stats().SpawnedTotal
	var wg sync.WaitGroup
	for range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			env, e := s.EnvFor(ctx, row, nil)
			if e != nil {
				t.Error(e)
				return
			}
			m := map[string]string{}
			for _, v := range env {
				m[v[0]] = v[1]
			}
			if m["AWS_ACCESS_KEY_ID"] != "ASSUMED" {
				t.Error(m)
			}
			if _, ok := m["AWS_PROFILE"]; ok {
				t.Error("profile survives explicit assume", m)
			}
		}()
	}
	wg.Wait()
	if after := s.runner.Stats().SpawnedTotal; after != before {
		t.Fatal("cache missed", before, after)
	}
	var captured pty.CommandSpec
	s.spawn = func(_ context.Context, ws, user, provider string, spec pty.CommandSpec, title string, meta json.RawMessage) (sessionmodel.Session, error) {
		if ws != "ws" || user != root.ID || provider != "aws" || title != "aws sso login · sso" {
			t.Fatal(ws, user, provider, title)
		}
		captured = spec
		return sessionmodel.Session{ID: "login-fixture"}, nil
	}
	session, e := s.Login(ctx, a.ID, "ws", root.ID)
	if e != nil || session.ID != "login-fixture" {
		t.Fatal(session, e)
	}
	if !reflect.DeepEqual(captured.Args, []string{"sso", "login", "--profile", "fixture-profile"}) {
		t.Fatal(captured)
	}
	m := map[string]string{}
	for _, v := range captured.Env {
		m[v[0]] = v[1]
	}
	if m["AWS_PROFILE"] != "fixture-profile" || m["AWS_ACCESS_KEY_ID"] != "" {
		t.Fatal("login assumes role", m)
	}
	if s.credentials.Get(a.ID, "fixture-profile") != nil {
		t.Fatal("login retained exported credentials")
	}
}

func TestSourceAWSServiceUpdateMergesAndDropsSecretsOnProfileSwitch(t *testing.T) {
	s, root, secret, _ := serviceFixture(t)
	ctx := context.Background()
	a, e := s.Create(ctx, root.ID, UpsertAccountRequest{Name: ptr("keys"), AuthMode: ptr(AccessKeys), AccessKeyID: ptr("A"), SecretAccessKey: ptr("old"), SessionToken: ptr("keep")})
	if e != nil {
		t.Fatal(e)
	}
	_, e = s.Update(ctx, a.ID, root, UpsertAccountRequest{Name: ptr(" renamed "), SecretAccessKey: ptr(" "), SessionToken: ptr("")})
	if e != nil {
		t.Fatal(e)
	}
	raw, ok, e := secret.Get("aws-" + a.ID)
	if e != nil || !ok {
		t.Fatal(e)
	}
	var k keySecret
	if e = json.Unmarshal([]byte(raw), &k); e != nil {
		t.Fatal(e)
	}
	if k.SecretAccessKey != "old" || k.SessionToken != nil {
		t.Fatal(k)
	}
	changed, e := s.Update(ctx, a.ID, root, UpsertAccountRequest{AuthMode: ptr(Profile), Profile: ptr("new-profile"), RoleARN: ptr(" "), EndpointURL: ptr(" ")})
	if e != nil {
		t.Fatal(e)
	}
	if changed.Name != "renamed" || changed.AccessKeyID != nil || changed.Profile == nil || *changed.Profile != "new-profile" {
		t.Fatal(changed)
	}
	if _, ok, e := secret.Get("aws-" + a.ID); e != nil || ok {
		t.Fatal("key retained", ok, e)
	}
	row, e := s.Repo.Get(ctx, a.ID)
	if e != nil || row.SecretRef != nil {
		t.Fatal(row, e)
	}
}
func TestSourceAWSServiceExpiredExportFailsAndOldCLIFallsBack(t *testing.T) {
	s, root, _, _ := serviceFixture(t)
	ctx := context.Background()
	a, e := s.Create(ctx, root.ID, UpsertAccountRequest{Name: ptr("sso"), AuthMode: ptr(Profile), Profile: ptr("private")})
	if e != nil {
		t.Fatal(e)
	}
	row, e := s.Repo.Get(ctx, a.ID)
	if e != nil {
		t.Fatal(e)
	}
	bin, _ := s.binary()
	if e := os.WriteFile(bin, []byte("#!/bin/sh\nprintf 'ExpiredToken' >&2\nexit 254\n"), 0700); e != nil {
		t.Fatal(e)
	}
	s.credentials.Evict(a.ID)
	if _, e := s.EnvFor(ctx, row, nil); e == nil || !strings.Contains(e.Error(), "login required: the sign-in for AWS profile 'private' has expired") {
		t.Fatal(e)
	}
	if e := os.WriteFile(bin, []byte("#!/bin/sh\nprintf 'unknown command' >&2\nexit 254\n"), 0700); e != nil {
		t.Fatal(e)
	}
	before := s.runner.Stats().SpawnedTotal
	env, e := s.EnvFor(ctx, row, nil)
	if e != nil {
		t.Fatal(e)
	}
	if len(env) == 0 {
		t.Fatal("no profile fallback")
	}
	_, e = s.EnvFor(ctx, row, nil)
	if e != nil {
		t.Fatal(e)
	}
	if after := s.runner.Stats().SpawnedTotal; after != before+1 {
		t.Fatal("backoff absent", before, after)
	}
}

func TestSourceAWSServiceDelegateOnlyChangesPresentationWithoutSecretRead(t *testing.T) {
	s, root, _, _ := serviceFixture(t)
	ctx := context.Background()
	a, e := s.Create(ctx, root.ID, UpsertAccountRequest{Name: ptr("keys"), AuthMode: ptr(AccessKeys), AccessKeyID: ptr("A"), SecretAccessKey: ptr("old")})
	if e != nil {
		t.Fatal(e)
	}
	user, e := identity.New(s.store).Create(ctx, "aws-delegate", "x", "delegate", false)
	if e != nil {
		t.Fatal(e)
	}
	if e := s.store.WithWrite(ctx, func(tx *sql.Tx) error {
		_, e := tx.Exec("INSERT INTO user_feature_grants(user_id,feature,capability) VALUES(?,?,?)", user.ID, "aws", "view")
		return e
	}); e != nil {
		t.Fatal(e)
	}
	repo := access.NewResourceAccessRepo(s.store)
	policy, e := repo.GetPolicy(ctx, access.AWSAccount, a.ID)
	if e != nil {
		t.Fatal(e)
	}
	policy.Rules = append(policy.Rules, access.AccessRule{ID: "delegate", SubjectKind: access.SubjectUser, SubjectID: user.ID, Effect: access.Allow, Operations: []string{"discover", "configure"}, GrantableOperations: []string{}})
	if _, e := repo.PutPolicy(ctx, policy, policy.Revision, access.AccessActor{RealUserID: root.ID}); e != nil {
		t.Fatal(e)
	}
	before := s.runner.Stats().SpawnedTotal
	got, e := s.Update(ctx, a.ID, user, UpsertAccountRequest{Name: ptr("safe"), AuthMode: ptr(AccessKeys), AccessKeyID: ptr("A"), Region: ptr(a.Region), Color: ptr("blue"), SecretAccessKey: ptr(" ")})
	if e != nil || got.Name != "safe" {
		t.Fatal(got, e)
	}
	if s.runner.Stats().SpawnedTotal != before {
		t.Fatal("delegate probed execution config")
	}
	for _, req := range []UpsertAccountRequest{{AccessKeyID: ptr("B")}, {SessionToken: ptr("")}, {Region: ptr("eu-west-1")}, {RoleARN: ptr("role")}, {SecretAccessKey: ptr("replacement")}} {
		if _, e := s.Update(ctx, a.ID, user, req); e == nil || !strings.Contains(e.Error(), "only root can change AWS identity or execution configuration") {
			t.Fatal(req, e)
		}
	}
}

func TestSourceAWSPermissionsCacheAndLoginRequiredNotPersisted(t *testing.T) {
	s, root, _, _ := serviceFixture(t)
	ctx := context.Background()
	a, e := s.Create(ctx, root.ID, UpsertAccountRequest{Name: ptr("keys"), AuthMode: ptr(AccessKeys), AccessKeyID: ptr("A"), SecretAccessKey: ptr("private")})
	if e != nil {
		t.Fatal(e)
	}
	bin, _ := s.binary()
	script := `#!/bin/sh
case "$1 $2" in
 "sts get-caller-identity") printf '{"Account":"123","Arn":"arn:fixture"}' ;;
 "sqs list-queues") printf 'AccessDenied' >&2;exit 254 ;;
 *) printf '{}' ;;
esac
`
	if e := os.WriteFile(bin, []byte(script), 0700); e != nil {
		t.Fatal(e)
	}
	before := s.runner.Stats().SpawnedTotal
	p, e := s.Permissions(ctx, a.ID, false)
	if e != nil {
		t.Fatal(e)
	}
	if p.LoginRequired || p.Services.SQS != Denied || p.Services.RDS != Allowed || p.Identity == nil {
		t.Fatal(p)
	}
	_, e = s.Permissions(ctx, a.ID, false)
	if e != nil {
		t.Fatal(e)
	}
	if s.runner.Stats().SpawnedTotal != before+7 {
		t.Fatal("permission cache missed")
	}
	if e := os.WriteFile(bin, []byte("#!/bin/sh\nprintf 'ExpiredToken' >&2\nexit 254\n"), 0700); e != nil {
		t.Fatal(e)
	}
	p, e = s.Permissions(ctx, a.ID, true)
	if e != nil || !p.LoginRequired || p.Services.S3 != Unknown {
		t.Fatal(p, e)
	}
	row, e := s.Repo.Get(ctx, a.ID)
	if e != nil {
		t.Fatal(e)
	}
	cached := DecodePermissions(*row.Permissions)
	if cached == nil || cached.LoginRequired || cached.Services.SQS != Denied {
		t.Fatal("expired result replaced old snapshot", cached)
	}
	response, e := s.Test(ctx, a.ID)
	if e != nil || response.OK || !response.LoginRequired || response.Identity != nil {
		t.Fatal(response, e)
	}
}
