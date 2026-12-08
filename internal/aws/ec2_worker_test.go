package aws

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"

	"otto/internal/aws/normalize"
)

func TestEC2InstalledReadKeepsSQLAccountAndContinuesWithoutReplay(t *testing.T) {
	s, root, _, _ := serviceFixture(t)
	ctx := context.Background()
	account, err := s.Create(ctx, root.ID, UpsertAccountRequest{
		Name: ptr("Synthetic AWS account"), AuthMode: ptr(AccessKeys),
		AccessKeyID: ptr("fixture"), SecretAccessKey: ptr("synthetic-only"),
	})
	if err != nil {
		t.Fatal(err)
	}
	row, err := s.Repo.Get(ctx, account.ID)
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var tokens []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Error(err)
		}
		next := r.PostForm.Get("NextToken")
		mu.Lock()
		tokens = append(tokens, next)
		mu.Unlock()
		if r.PostForm.Get("Action") != "DescribeInstances" || r.PostForm.Get("Version") != "2016-11-15" ||
			r.PostForm.Get("MaxResults") != "1000" || r.PostForm.Get("Filter.1.Value.1") != "running" {
			t.Error(r.PostForm)
		}
		id, continuation := "i-00000001", "<nextToken>a/b</nextToken>"
		if next != "" {
			id, continuation = "i-00000002", ""
		}
		fmt.Fprintf(w, "<response><reservationSet><item><instancesSet><item><instanceId>%s</instanceId></item></instancesSet></item></reservationSet>%s</response>", id, continuation)
	}))
	defer server.Close()
	s.native = NewNativeClient(NativeOptions{Mode: NativeAWS, Endpoint: server.URL})
	query := normalize.EC2Query{Region: ptr("eu-west-1"), State: ptr("running")}
	before := s.runner.Stats().SpawnedTotal
	stock, err := s.ListEC2(ctx, row, query)
	mu.Lock()
	if err != nil || !reflect.DeepEqual(tokens, []string{"", "a/b"}) {
		mu.Unlock()
		t.Fatal(tokens, err)
	}
	tokens = nil
	mu.Unlock()
	workerCalls := 0
	result, err := s.ListEC2WithProjector(ctx, row, query, func(_ context.Context, fetch EC2PageSource) ([]normalize.EC2Instance, bool) {
		workerCalls++
		page, more, ok := fetch()
		mu.Lock()
		defer mu.Unlock()
		if page == "" || !more || !ok || !reflect.DeepEqual(tokens, []string{""}) {
			t.Fatalf("first page was not causally dispatched: %s %v %v %v", page, more, ok, tokens)
		}
		return nil, false
	})
	want, _ := json.Marshal(stock)
	got, _ := json.Marshal(result)
	mu.Lock()
	defer mu.Unlock()
	if err != nil || string(got) != string(want) || workerCalls != 1 || !reflect.DeepEqual(tokens, []string{"", "a/b"}) {
		t.Fatalf("fallback changed bytes or replayed a page: %s %s %v %v %d", got, want, err, tokens, workerCalls)
	}
	if s.runner.Stats().SpawnedTotal != before {
		t.Fatal("worker decline started an extra CLI")
	}
	rowAfter, err := s.Repo.Get(ctx, account.ID)
	if err != nil || !reflect.DeepEqual(rowAfter.CreatedBy, row.CreatedBy) || rowAfter.SecretRef == nil || row.SecretRef == nil || *rowAfter.SecretRef != *row.SecretRef {
		t.Fatal("saved account authority changed", err)
	}
}

func TestEC2InstalledReadCannotAcceptPartialContinuation(t *testing.T) {
	s, root, _, _ := serviceFixture(t)
	ctx := context.Background()
	account, err := s.Create(ctx, root.ID, UpsertAccountRequest{
		Name: ptr("Synthetic AWS account"), AuthMode: ptr(AccessKeys),
		AccessKeyID: ptr("fixture"), SecretAccessKey: ptr("synthetic-only"),
	})
	if err != nil {
		t.Fatal(err)
	}
	row, err := s.Repo.Get(ctx, account.ID)
	if err != nil {
		t.Fatal(err)
	}
	var pages atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pages.Add(1)
		if err := r.ParseForm(); err != nil {
			t.Error(err)
		}
		if r.PostForm.Get("NextToken") == "" {
			io.WriteString(w, "<response><nextToken>remaining</nextToken></response>")
			return
		}
		io.WriteString(w, "<response><reservationSet><item><instancesSet><item><instanceId>i-00000001</instanceId></item></instancesSet></item></reservationSet></response>")
	}))
	defer server.Close()
	s.native = NewNativeClient(NativeOptions{Mode: NativeAWS, Endpoint: server.URL})
	query := normalize.EC2Query{Region: ptr("eu-west-1")}
	result, err := s.ListEC2WithProjector(ctx, row, query, func(_ context.Context, fetch EC2PageSource) ([]normalize.EC2Instance, bool) {
		fetch()
		return []normalize.EC2Instance{{InstanceID: "partial"}}, true
	})
	if err != nil || pages.Load() != 2 || len(result.Instances) != 1 || result.Instances[0].InstanceID != "i-00000001" {
		t.Fatalf("partial result accepted, or existing pages replayed: %v pages=%d err=%v", result, pages.Load(), err)
	}
}
