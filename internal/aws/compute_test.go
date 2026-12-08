package aws

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"otto/internal/auth"
	"otto/internal/aws/normalize"
	"strings"
	"testing"
)

func TestSourceEC2NativeListFallbackAndTypedPowerConfirmation(t *testing.T) {
	s, root, _, _ := serviceFixture(t)
	ctx := context.Background()
	a, e := s.Create(ctx, root.ID, UpsertAccountRequest{Name: ptr("keys"), AuthMode: ptr(AccessKeys), AccessKeyID: ptr("A"), SecretAccessKey: ptr("private")})
	if e != nil {
		t.Fatal(e)
	}
	row, e := s.Repo.Get(ctx, a.ID)
	if e != nil {
		t.Fatal(e)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `<DescribeInstancesResponse><reservationSet><item><instancesSet><item><instanceId>i-0abc1234</instanceId><instanceState><name>running</name></instanceState><tagSet><item><key>Name</key><value>web</value></item></tagSet></item></instancesSet></item></reservationSet></DescribeInstancesResponse>`)
	}))
	defer server.Close()
	s.native = NewNativeClient(NativeOptions{Endpoint: server.URL})
	if _, e := s.Run(ctx, row, nil, []string{"sts", "get-caller-identity"}); e != nil {
		t.Fatal(e)
	}
	touchedBefore, e := s.Repo.Get(ctx, a.ID)
	if e != nil || touchedBefore.LastUsedAt == nil {
		t.Fatal(touchedBefore, e)
	}
	before := s.runner.Stats().SpawnedTotal
	list, e := s.ListEC2(ctx, row, normalize.EC2Query{Q: ptr(" web ")})
	if e != nil || len(list.Instances) != 1 {
		t.Fatal(list, e)
	}
	touchedAfter, e := s.Repo.Get(ctx, a.ID)
	if e != nil || touchedAfter.LastUsedAt == nil || !touchedAfter.LastUsedAt.Equal(*touchedBefore.LastUsedAt) {
		t.Fatal("native success bypassed shared 60-second touch throttle", touchedBefore.LastUsedAt, touchedAfter.LastUsedAt, e)
	}
	if s.runner.Stats().SpawnedTotal != before {
		t.Fatal("native list spawned CLI")
	}
	if _, e := s.ListEC2(ctx, row, normalize.EC2Query{State: ptr("bogus")}); e == nil {
		t.Fatal("state accepted")
	}
	if _, e := s.PowerEC2(ctx, row, "i-0abc1234", normalize.PowerStop, nil, nil); e == nil || !strings.Contains(e.Error(), "confirm_id must equal") {
		t.Fatal(e)
	}
	bin, _ := s.binary()
	script := `#!/bin/sh
case "$2" in
 start-instances) printf '{"StartingInstances":[{"PreviousState":{"Name":"stopped"},"CurrentState":{"Name":"pending"}}]}' ;;
 describe-instances) printf '{"Reservations":[{"Instances":[{"InstanceId":"i-0abc1234","State":{"Name":"running"}}]}]}' ;;
 reboot-instances) printf '{}' ;;
esac
`
	if e := os.WriteFile(bin, []byte(script), 0700); e != nil {
		t.Fatal(e)
	}
	change, e := s.PowerEC2(ctx, row, "i-0abc1234", normalize.PowerStart, nil, nil)
	if e != nil || change.CurrentState != "pending" {
		t.Fatal(change, e)
	}
	person := auth.WithRequestCredential(ctx, auth.RequestCredential{})
	change, e = s.PowerEC2(person, row, "i-0abc1234", normalize.PowerReboot, ptr("i-0abc1234"), nil)
	if e != nil || change.PreviousState != "running" || change.CurrentState != "running" {
		t.Fatal(change, e)
	}
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "not XML") }))
	defer proxy.Close()
	s.native = NewNativeClient(NativeOptions{Endpoint: proxy.URL})
	list, e = s.ListEC2(ctx, row, normalize.EC2Query{})
	if e != nil || len(list.Instances) != 1 {
		t.Fatal("transport fallback", list, e)
	}
}
func TestSourceRDSEKSRealCLIBindingsAndBestEffortDescribe(t *testing.T) {
	s, root, _, _ := serviceFixture(t)
	ctx := context.Background()
	a, e := s.Create(ctx, root.ID, UpsertAccountRequest{Name: ptr("keys"), AuthMode: ptr(AccessKeys), AccessKeyID: ptr("A"), SecretAccessKey: ptr("private")})
	if e != nil {
		t.Fatal(e)
	}
	row, e := s.Repo.Get(ctx, a.ID)
	if e != nil {
		t.Fatal(e)
	}
	bin, _ := s.binary()
	script := `#!/bin/sh
case "$1 $2" in
 "rds describe-db-instances") printf '{"DBInstances":[{"DBInstanceIdentifier":"private-db","Engine":"postgres","DBInstanceStatus":"available"}]}' ;;
 "eks list-clusters") printf '{"clusters":["good","failed"]}' ;;
 "eks describe-cluster") if [ "$4" = failed ]; then printf 'AccessDenied' >&2;exit 254; fi; printf '{"cluster":{"name":"good","status":"ACTIVE"}}' ;;
 "eks list-nodegroups") printf '{"nodegroups":["first","bad"]}' ;;
 "eks describe-nodegroup") if [ "$6" = bad ];then exit 254;fi;printf '{"nodegroup":{"nodegroupName":"first"}}' ;;
esac
`
	if e := os.WriteFile(bin, []byte(script), 0700); e != nil {
		t.Fatal(e)
	}
	dbs, e := s.ListRDS(ctx, row, normalize.RDSQuery{Q: ptr(" postgres ")})
	if e != nil || len(dbs.Instances) != 1 {
		t.Fatal(dbs, e)
	}
	detail, e := s.DescribeRDS(ctx, row, "private-db", nil)
	if e != nil || detail.Identifier != "private-db" {
		t.Fatal(detail, e)
	}
	clusters, e := s.ListEKS(ctx, row, nil)
	if e != nil || len(clusters.Clusters) != 2 || clusters.Clusters[1].Status != "UNKNOWN" {
		t.Fatal(clusters, e)
	}
	cluster, e := s.DescribeEKS(ctx, row, "good", nil)
	if e != nil || len(cluster.Nodegroups) != 1 || cluster.Nodegroups[0].Name != "first" {
		t.Fatal(cluster, e)
	}
}
