package awshttp

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"otto/internal/access"
	"otto/internal/auth"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func grantUser(t *testing.T, f *fixture, features ...string) {
	t.Helper()
	if e := f.store.WithWrite(context.Background(), func(tx *sql.Tx) error {
		for _, feature := range features {
			if _, e := tx.Exec("INSERT INTO user_feature_grants(user_id,feature,capability) VALUES(?,?,?)", f.user.ID, feature, "view"); e != nil {
				return e
			}
		}
		return nil
	}); e != nil {
		t.Fatal(e)
	}
}
func resourceUser(t *testing.T, f *fixture, id string, ops []string, children *[]string) {
	t.Helper()
	repo := access.NewResourceAccessRepo(f.store)
	p, e := repo.GetPolicy(context.Background(), access.AWSAccount, id)
	if e != nil {
		t.Fatal(e)
	}
	p.Rules = append(p.Rules, access.AccessRule{ID: "reader", SubjectKind: access.SubjectUser, SubjectID: f.user.ID, Effect: access.Allow, Operations: ops, Children: children, GrantableOperations: []string{}})
	if _, e := repo.PutPolicy(context.Background(), p, p.Revision, access.AccessActor{RealUserID: f.root.ID}); e != nil {
		t.Fatal(e)
	}
}
func TestAWSHTTPSourceDiscoveryRedactsAndParentPageRemainsRequired(t *testing.T) {
	f := setup(t)
	id := f.create(t)
	grantUser(t, f, "aws_s3")
	children := []string{"bucket:logs-prod"}
	resourceUser(t, f, id, []string{"discover", "s3_list", "s3_read"}, &children)
	f.actor = &f.user
	before, _ := os.ReadFile(filepath.Join(f.dir, "calls.log"))
	w := f.call("GET", "/aws/accounts/"+id+"/s3/buckets", "")
	if w.Code != 404 {
		t.Fatal(w.Code, w.Body.String())
	}
	after, _ := os.ReadFile(filepath.Join(f.dir, "calls.log"))
	if !bytes.Equal(before, after) {
		t.Fatal("no parent page request called AWS")
	}
	grantUser(t, f, "aws")
	w = f.call("GET", "/aws/accounts", "")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var rows []map[string]any
	if e := json.Unmarshal(w.Body.Bytes(), &rows); e != nil || len(rows) != 1 {
		t.Fatal(rows, e)
	}
	if rows[0]["profile"] != nil || rows[0]["created_by"] != nil || rows[0]["identity"] != nil {
		t.Fatal(rows)
	}
	w = f.call("POST", "/aws/accounts/"+id+"/test", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "Connection succeeded") || strings.Contains(w.Body.String(), "arn:aws") {
		t.Fatal(w.Code, w.Body.String())
	}
	w = f.call("GET", "/aws/accounts/"+id+"/s3/buckets", "")
	if w.Code != 200 || strings.Contains(w.Body.String(), "unrelated-private") {
		t.Fatal(w.Code, w.Body.String())
	}
}
func TestAWSHTTPSourceAgentCannotInstallOrImportKubeconfig(t *testing.T) {
	f := setup(t)
	id := f.create(t)
	original := f.resolve
	f.resolve = func(r *http.Request) (auth.Context, error) {
		a, e := original(r)
		s := "private-agent"
		a.ManagedSessionID = &s
		return a, e
	}
	for _, path := range []string{"/aws/install", "/aws/accounts/" + id + "/eks/clusters/prod-eu/import-kubeconfig"} {
		w := f.call("POST", path, `{}`)
		if w.Code != 403 || !strings.Contains(w.Body.String(), "cannot administer Otto") {
			t.Fatal(path, w.Code, w.Body.String())
		}
	}
}
func TestAWSHTTPLiveS3ReadRevocationClosesIdleChild(t *testing.T) {
	f := setup(t)
	id := f.create(t)
	grantUser(t, f, "aws", "aws_s3")
	children := []string{"bucket:logs-prod"}
	resourceUser(t, f, id, []string{"discover", "s3_read"}, &children)
	f.actor = &f.user
	bin := filepath.Join(f.dir, "aws")
	script := `#!/bin/sh
case "$1 $2" in
 "s3api head-object") printf '{"ContentLength":100,"ContentType":"text/plain"}' ;;
 "s3 cp") printf hello;exec /bin/sleep 30 ;;
esac
`
	if e := os.WriteFile(bin, []byte(script), 0700); e != nil {
		t.Fatal(e)
	}
	server := httptest.NewServer(f.h)
	defer server.Close()
	client := server.Client()
	client.Timeout = 4 * time.Second
	response, e := client.Get(server.URL + "/api/v1/aws/accounts/" + id + "/s3/buckets/logs-prod/download?key=a.txt")
	if e != nil {
		t.Fatal(e)
	}
	defer response.Body.Close()
	prefix := make([]byte, 5)
	if _, e = io.ReadFull(response.Body, prefix); e != nil || string(prefix) != "hello" {
		t.Fatal(string(prefix), e)
	}
	repo := access.NewResourceAccessRepo(f.store)
	p, e := repo.GetPolicy(context.Background(), access.AWSAccount, id)
	if e != nil {
		t.Fatal(e)
	}
	p.Rules = p.Rules[:1]
	if _, e = repo.PutPolicy(context.Background(), p, p.Revision, access.AccessActor{RealUserID: f.root.ID}); e != nil {
		t.Fatal(e)
	}
	started := time.Now()
	_, e = io.ReadAll(response.Body)
	if e == nil || time.Since(started) > 2500*time.Millisecond {
		t.Fatal("revocation did not abort framed body", time.Since(started), e)
	}
}

func TestAWSHTTPSourceDelegateCannotRepointCredentials(t *testing.T) {
	f := setup(t)
	id := f.create(t)
	if err := f.store.WithWrite(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.Exec("INSERT INTO user_feature_grants(user_id,feature,capability) VALUES(?,?,?)", f.user.ID, "aws", "admin")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	resourceUser(t, f, id, []string{"discover", "configure"}, nil)
	f.actor = &f.user
	before, _ := os.ReadFile(filepath.Join(f.dir, "calls.log"))
	for _, body := range []string{`{"profile":"hidden-admin"}`, `{"role_arn":"arn:aws:iam::123456789012:role/Hidden"}`, `{"endpoint_url":"https://hidden.example"}`, `{"auth_mode":"access_keys","access_key_id":"x","secret_access_key":"y"}`} {
		if w := f.call("PATCH", "/aws/accounts/"+id, body); w.Code != 403 {
			t.Fatal(body, w.Code, w.Body.String())
		}
	}
	if w := f.call("POST", "/aws/accounts", `{"name":"alias","auth_mode":"profile","profile":"hidden-admin","region":"eu-west-1"}`); w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := f.call("PATCH", "/aws/accounts/"+id, `{"name":"renamed","auth_mode":"profile","profile":"dev","region":"eu-west-1"}`); w.Code != 200 || !strings.Contains(w.Body.String(), "renamed") {
		t.Fatal(w.Code, w.Body.String())
	}
	after, _ := os.ReadFile(filepath.Join(f.dir, "calls.log"))
	if !bytes.Equal(before, after) {
		t.Fatal("delegate operation read/probed ambient credentials")
	}
}
