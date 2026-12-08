package awshttp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"otto/internal/access"
	"otto/internal/aws"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestAWSHTTPSourceS3BucketPagination(t *testing.T) {
	ctx := context.Background()
	fixtureBin := filepath.Join(t.TempDir(), "aws-page-fixture")
	const cursor = "fixture+/=:"
	const shell = `#!/bin/sh
case "$*" in
  'configure export-credentials --profile pagination-fixture --format process')
    printf '%s\n' '{}'
    exit 0
    ;;
esac
printf '%s\n' "$*" >> "$0.calls" || exit 10
case "$*" in
  's3api list-buckets --output json')
    printf '%s\n' '{"Buckets":[{"Name":"hidden-bucket"},{"Name":"visible-bucket"}]}'
    ;;
  's3api list-buckets --max-buckets 200 --output json')
    printf '%s\n' '{"Buckets":[{"Name":"hidden-bucket"}],"ContinuationToken":"fixture+/=:"}'
    ;;
  's3api list-buckets --max-buckets 200 --continuation-token=fixture+/=: --output json')
    printf '%s\n' '{"Buckets":[{"Name":"hidden-bucket"},{"Name":"visible-bucket"}],"ContinuationToken":""}'
    ;;
  's3api list-buckets --continuation-token=fixture+/=: --output json')
    printf '%s\n' '{"Buckets":[{"Name":"visible-bucket"}]}'
    ;;
  's3api list-buckets --max-buckets 1 --output json'|'s3api list-buckets --max-buckets 1000 --output json')
    printf '%s\n' '{"Buckets":[{"Name":"visible-bucket"}]}'
    ;;
  *) exit 11 ;;
esac
`
	if err := os.WriteFile(fixtureBin, []byte(shell), 0700); err != nil {
		t.Fatal(err)
	}
	binaryCalls := 0
	f := setupWithAWS(t, func(o *aws.Options) {
		o.Binary = func() (string, error) {
			binaryCalls++
			return fixtureBin, nil
		}
	})
	profile := "pagination-fixture"
	row, err := f.svc.Repo.Create(ctx, aws.NewAccount{
		Name: "Bucket pagination fixture", AuthMode: string(aws.Profile), Profile: &profile,
		Region: "eu-west-1", Params: json.RawMessage("{}"), CreatedBy: &f.root.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := aws.InitializeAccess(ctx, f.store, f.root, row.ID); err != nil {
		t.Fatal(err)
	}
	path := "/aws/accounts/" + row.ID + "/s3/buckets"
	encoded := url.QueryEscape(cursor)
	grantUser(t, f, "aws", "aws_s3")
	f.actor = &f.user

	rejected := func(t *testing.T, query string, status int, detail string) {
		t.Helper()
		before := binaryCalls
		w := f.call(http.MethodGet, path+query, "")
		if w.Code != status || (detail != "" && !strings.Contains(w.Body.String(), detail)) {
			t.Fatalf("bucket-list refusal: got %d %s, want %d containing %q", w.Code, w.Body, status, detail)
		}
		if binaryCalls != before {
			t.Fatalf("rejected bucket list resolved CLI %d times", binaryCalls-before)
		}
	}
	if !t.Run("discovery-denied-before-supplier", func(t *testing.T) {
		rejected(t, "?max=200&token="+encoded, http.StatusNotFound, "")
	}) {
		return
	}

	repo := access.NewResourceAccessRepo(f.store)
	policy, err := repo.GetPolicy(ctx, access.AWSAccount, row.ID)
	if err != nil {
		t.Fatal(err)
	}
	buckets := []string{"bucket:visible-bucket"}
	policy.Rules = append(policy.Rules,
		access.AccessRule{ID: "fixture-discover", SubjectKind: access.SubjectUser, SubjectID: f.user.ID, Effect: access.Allow, Operations: []string{"discover"}},
		access.AccessRule{ID: "fixture-bucket", SubjectKind: access.SubjectUser, SubjectID: f.user.ID, Effect: access.Allow, Operations: []string{"s3_list"}, Children: &buckets},
	)
	if _, err := repo.PutPolicy(ctx, policy, policy.Revision, access.AccessActor{RealUserID: f.root.ID}); err != nil {
		t.Fatal(err)
	}

	read := func(t *testing.T, query string, bucketNames []string, next string) {
		t.Helper()
		w := f.call(http.MethodGet, path+query, "")
		if w.Code != http.StatusOK {
			t.Fatalf("bucket-list response: got %d %s", w.Code, w.Body)
		}
		var result struct {
			Buckets   []aws.S3Bucket  `json:"buckets"`
			NextToken json.RawMessage `json:"next_token"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		if result.Buckets == nil {
			t.Fatal("buckets must be an array")
		}
		names := make([]string, 0, len(result.Buckets))
		for _, item := range result.Buckets {
			names = append(names, item.Name)
		}
		if !reflect.DeepEqual(names, bucketNames) || (next == "" && result.NextToken != nil) ||
			(next != "" && string(result.NextToken) != `"`+next+`"`) {
			t.Fatalf("bucket-list page = (%v, %s), want (%v, %q)", names, result.NextToken, bucketNames, next)
		}
	}
	visible := []string{"visible-bucket"}
	if !t.Run("bare-scoped-list", func(t *testing.T) {
		read(t, "", visible, "")
	}) {
		return
	}
	if !t.Run("first-page-empty-after-filter-keeps-token", func(t *testing.T) {
		read(t, "?max=200", []string{}, cursor)
	}) {
		return
	}
	t.Run("continued-page-filters-again-and-omits-empty-token", func(t *testing.T) {
		read(t, "?max=200&token="+encoded, visible, "")
	})
	t.Run("optional-max-and-bounds", func(t *testing.T) {
		read(t, "?token="+encoded, visible, "")
		read(t, "?max=0", visible, "")
		read(t, "?max=2500", visible, "")
		rejected(t, "?max=4294967296", http.StatusBadRequest, "number too large")
	})
	t.Run("native-token-refused-before-cli", func(t *testing.T) {
		rejected(t, "?max=200&token="+url.QueryEscape(aws.NativeTokenPrefix+"fixture-native"), http.StatusBadRequest, "this page token has expired")
	})
	t.Run("cli-expandable-token-refused-before-cli", func(t *testing.T) {
		rejected(t, "?token="+url.QueryEscape(" FiLe://fixture"), http.StatusBadRequest, "token must not start with")
	})

	calls, err := os.ReadFile(fixtureBin + ".calls")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"s3api list-buckets --output json",
		"s3api list-buckets --max-buckets 200 --output json",
		"s3api list-buckets --max-buckets 200 --continuation-token=" + cursor + " --output json",
		"s3api list-buckets --continuation-token=" + cursor + " --output json",
		"s3api list-buckets --max-buckets 1 --output json",
		"s3api list-buckets --max-buckets 1000 --output json",
	}
	if got := strings.Split(strings.TrimSuffix(string(calls), "\n"), "\n"); !reflect.DeepEqual(got, want) {
		t.Fatalf("bucket-list calls = %q, want %q", got, want)
	}
}
