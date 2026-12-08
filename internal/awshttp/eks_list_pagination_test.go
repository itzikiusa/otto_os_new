package awshttp

import (
	"context"
	"encoding/json"
	"fmt"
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

func TestAWSHTTPSourceEKSExplicitRegionPagination(t *testing.T) {
	ctx := context.Background()
	bin := filepath.Join(t.TempDir(), "eks-page-fixture")
	const token = "fixture+/:="
	const defaultToken = "default+/=:"
	const shim = `#!/bin/sh
case "$*" in
  'configure export-credentials --profile eks-page-fixture --format process')
    printf '%s\n' '{}'
    exit 0
    ;;
esac
printf '%s %s\n' "${AWS_REGION}" "$*" >> "$0.calls" || exit 10
case "${AWS_REGION}:$*" in
  'eu-west-1:eks list-clusters --output json')
    printf '%s\n' '{"clusters":["fixture-bare"]}'
    ;;
  'us-east-1:eks list-clusters --output json'|'us-east-1:eks list-clusters --max-items 100 --output json')
    printf '%s\n' '{"clusters":["fixture-01","fixture-02","fixture-03","fixture-04","fixture-05","fixture-06","fixture-07","fixture-08","fixture-09","fixture-10","fixture-11","fixture-12","fixture-13","fixture-14","fixture-15","fixture-16","fixture-17","fixture-18","fixture-19","fixture-20","fixture-21"],"NextToken":"fixture+/:="}'
    ;;
  'us-east-1:eks list-clusters --max-items 100 --starting-token=fixture+/:= --output json')
    printf '%s\n' '{"clusters":["fixture-22"],"NextToken":""}'
    ;;
  'eu-west-1:eks list-clusters --max-items 1 --output json')
    printf '%s\n' '{"clusters":["fixture-default"],"NextToken":"default+/=:"}'
    ;;
  'eu-west-1:eks list-clusters --max-items 100 --starting-token=default+/=: --output json')
    printf '%s\n' '{"clusters":["fixture-default-next"]}'
    ;;
  'us-east-1:eks list-nodegroups --cluster-name fixture-21 --output json')
    printf '%s\n' '{"nodegroups":[]}'
    ;;
  *)
    [ "$#" -eq 6 ] && [ "$1 $2 $3 $5 $6" = 'eks describe-cluster --name --output json' ] || exit 11
    case "${AWS_REGION}:$4" in
      eu-west-1:fixture-bare|eu-west-1:fixture-default|eu-west-1:fixture-default-next|us-east-1:fixture-0[1-9]|us-east-1:fixture-1[0-9]|us-east-1:fixture-2[012])
        printf '{"cluster":{"name":"%s","status":"ACTIVE","version":"1.29"}}\n' "$4"
        ;;
      *) exit 12 ;;
    esac
    ;;
esac
`
	if err := os.WriteFile(bin, []byte(shim), 0700); err != nil {
		t.Fatal(err)
	}
	binaryCalls := 0
	f := setupWithAWS(t, func(o *aws.Options) {
		o.Binary = func() (string, error) {
			binaryCalls++
			return bin, nil
		}
	})
	profile := "eks-page-fixture"
	row, err := f.svc.Repo.Create(ctx, aws.NewAccount{
		Name: "EKS pagination fixture", AuthMode: string(aws.Profile), Profile: &profile,
		Region: "eu-west-1", Params: json.RawMessage("{}"), CreatedBy: &f.root.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := aws.InitializeAccess(ctx, f.store, f.root, row.ID); err != nil {
		t.Fatal(err)
	}
	path := "/aws/accounts/" + row.ID + "/eks/clusters"
	encodedToken := url.QueryEscape(token)
	f.actor = &f.user
	grantUser(t, f, "aws", "aws_eks")

	refused := func(t *testing.T, suffix string, status int, detail string) {
		t.Helper()
		before := binaryCalls
		w := f.call(http.MethodGet, path+suffix, "")
		if w.Code != status || detail != "" && !strings.Contains(w.Body.String(), detail) {
			t.Fatalf("EKS refusal = %d %s, want %d containing %q", w.Code, w.Body, status, detail)
		}
		if binaryCalls != before {
			t.Fatalf("refused before supplier: binary resolved %d times", binaryCalls-before)
		}
	}
	const regionQuery = "?region=us-east-1"
	const firstPageQuery = regionQuery + "&max=100"
	if !t.Run("discover-and-eks-view-deny-before-supplier", func(t *testing.T) {
		refused(t, firstPageQuery, http.StatusNotFound, "")
		resourceUser(t, f, row.ID, []string{"discover"}, nil)
		refused(t, firstPageQuery, http.StatusForbidden, "eks_view")
	}) {
		return
	}
	repo := access.NewResourceAccessRepo(f.store)
	policy, err := repo.GetPolicy(ctx, access.AWSAccount, row.ID)
	if err != nil {
		t.Fatal(err)
	}
	policy.Rules = append(policy.Rules, access.AccessRule{ID: "fixture-eks-list", SubjectKind: access.SubjectUser,
		SubjectID: f.user.ID, Effect: access.Allow, Operations: []string{"eks_view"}})
	if _, err := repo.PutPolicy(ctx, policy, policy.Revision, access.AccessActor{RealUserID: f.root.ID}); err != nil {
		t.Fatal(err)
	}

	type rowDTO struct {
		Name           string          `json:"name"`
		Status         string          `json:"status"`
		Version        *string         `json:"version"`
		DetailsPending json.RawMessage `json:"details_pending"`
	}
	type pageDTO struct {
		Clusters  []rowDTO        `json:"clusters"`
		NextToken json.RawMessage `json:"next_token"`
		Truncated json.RawMessage `json:"truncated"`
	}
	readPage := func(t *testing.T, query string) pageDTO {
		t.Helper()
		w := f.call(http.MethodGet, path+query, "")
		var got pageDTO
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil {
			t.Fatalf("EKS page = %d %s", w.Code, w.Body)
		}
		return got
	}
	active := func(t *testing.T, row rowDTO, name string) {
		t.Helper()
		if row.Name != name || row.Status != "ACTIVE" || row.Version == nil || *row.Version != "1.29" || row.DetailsPending != nil {
			t.Fatalf("enriched row = %+v, want active %s", row, name)
		}
	}
	only := func(t *testing.T, page pageDTO, name string) {
		t.Helper()
		if len(page.Clusters) != 1 || page.NextToken != nil || page.Truncated != nil {
			t.Fatalf("expected one final row without cursor flags: %+v", page)
		}
		active(t, page.Clusters[0], name)
	}
	first := func(t *testing.T, page pageDTO) {
		t.Helper()
		if len(page.Clusters) != 21 || string(page.NextToken) != `"`+token+`"` || string(page.Truncated) != "true" {
			t.Fatalf("first EKS page = %d rows, cursor %s, truncated %s; want 21 rows, original cursor and true",
				len(page.Clusters), page.NextToken, page.Truncated)
		}
		for i, row := range page.Clusters[:20] {
			active(t, row, fmt.Sprintf("fixture-%02d", i+1))
		}
		if last := page.Clusters[20]; last.Name != "fixture-21" || last.Status != "UNKNOWN" || last.Version != nil || string(last.DetailsPending) != "true" {
			t.Fatalf("21st row was not deferred cleanly: %+v", last)
		}
	}
	if !t.Run("bare-keeps-legacy-list", func(t *testing.T) {
		only(t, readPage(t, ""), "fixture-bare")
	}) {
		return
	}
	if !t.Run("first-page-retains-name-and-cursor", func(t *testing.T) {
		first(t, readPage(t, firstPageQuery))
	}) {
		return
	}
	t.Run("opaque-continuation-and-final-shape", func(t *testing.T) {
		only(t, readPage(t, firstPageQuery+"&token="+encodedToken), "fixture-22")
	})
	t.Run("region-only-default-and-page-bounds", func(t *testing.T) {
		first(t, readPage(t, regionQuery))
		first(t, readPage(t, regionQuery+"&max=101"))
		defaultPage := readPage(t, "?max=0")
		if len(defaultPage.Clusters) != 1 || string(defaultPage.NextToken) != `"`+defaultToken+`"` || string(defaultPage.Truncated) != "true" {
			t.Fatalf("lower bound or account-default cursor lost: %+v", defaultPage)
		}
		active(t, defaultPage.Clusters[0], "fixture-default")
		only(t, readPage(t, "?token="+url.QueryEscape(defaultToken)), "fixture-default-next")
		refused(t, regionQuery+"&max=4294967296", http.StatusBadRequest, "number too large")
	})
	t.Run("opaque-token-refusals-before-supplier", func(t *testing.T) {
		refused(t, regionQuery+"&token="+url.QueryEscape(aws.NativeTokenPrefix+"fixture-native"), http.StatusBadRequest, "this page token has expired")
		refused(t, regionQuery+"&token="+url.QueryEscape(" FiLe://fixture"), http.StatusBadRequest, "token must not start with")
	})
	t.Run("ordinary-detail-hydrates-deferred-name", func(t *testing.T) {
		w := f.call(http.MethodGet, path+"/fixture-21"+regionQuery, "")
		var detail struct {
			Cluster    rowDTO `json:"cluster"`
			Nodegroups []any  `json:"nodegroups"`
		}
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &detail) != nil || detail.Nodegroups == nil || len(detail.Nodegroups) != 0 {
			t.Fatalf("EKS detail = %d %s", w.Code, w.Body)
		}
		active(t, detail.Cluster, "fixture-21")
	})

	log, err := os.ReadFile(bin + ".calls")
	if err != nil {
		t.Fatal(err)
	}
	firstCLI := "us-east-1 eks list-clusters --max-items 100 --output json"
	describe := func(region, name string) string {
		return region + " eks describe-cluster --name " + name + " --output json"
	}
	appendFirst := func(calls []string) []string {
		calls = append(calls, firstCLI)
		for i := 1; i <= 20; i++ {
			calls = append(calls, describe("us-east-1", fmt.Sprintf("fixture-%02d", i)))
		}
		return calls
	}
	want := appendFirst([]string{"eu-west-1 eks list-clusters --output json", describe("eu-west-1", "fixture-bare")})
	want = append(want, "us-east-1 eks list-clusters --max-items 100 --starting-token="+token+" --output json", describe("us-east-1", "fixture-22"))
	want = appendFirst(appendFirst(want))
	want = append(want, "eu-west-1 eks list-clusters --max-items 1 --output json", describe("eu-west-1", "fixture-default"),
		"eu-west-1 eks list-clusters --max-items 100 --starting-token="+defaultToken+" --output json", describe("eu-west-1", "fixture-default-next"),
		describe("us-east-1", "fixture-21"), "us-east-1 eks list-nodegroups --cluster-name fixture-21 --output json")
	if got := strings.Split(strings.TrimSuffix(string(log), "\n"), "\n"); !reflect.DeepEqual(got, want) {
		t.Fatalf("unexpected EKS CLI trace: got %q, want %q", got, want)
	}
}
