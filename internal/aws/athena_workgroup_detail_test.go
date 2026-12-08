package aws

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestAthenaWorkgroupDetailPinnedSignerAndStoredCache(t *testing.T) {
	s, root, _, _ := serviceFixture(t)
	ctx := context.Background()
	account, err := s.Create(ctx, root.ID, UpsertAccountRequest{
		Name: ptr("Private Athena fixture"), AuthMode: ptr(AccessKeys),
		AccessKeyID: ptr("athena-fixture-only"), SecretAccessKey: ptr("no-aws-authority"),
	})
	if err != nil {
		t.Fatal(err)
	}
	row, err := s.Repo.Get(ctx, account.ID)
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var payload struct {
			Name string `json:"WorkGroup"`
		}
		body, err := io.ReadAll(r.Body)
		if err != nil || json.Unmarshal(body, &payload) != nil ||
			r.Header.Get("X-Amz-Target") != "AmazonAthena.GetWorkGroup" ||
			!strings.Contains(r.Header.Get("Authorization"), "/athena/aws4_request") {
			t.Error("unexpected Athena signed request", err)
			w.WriteHeader(400)
			return
		}
		switch payload.Name {
		case "primary":
			io.WriteString(w, `{"WorkGroup":{"State":"DISABLED","Configuration":{"ResultConfiguration":{"OutputLocation":"s3://fixture/workgroup/"}}}}`)
		case "unset":
			io.WriteString(w, `{"WorkGroup":{}}`)
		case "denied":
			w.WriteHeader(403)
			io.WriteString(w, `{"__type":"AccessDeniedException","message":"fixture denied"}`)
		default:
			t.Error("unexpected requested workgroup")
			w.WriteHeader(400)
		}
	}))
	defer peer.Close()
	s.native = NewNativeClient(NativeOptions{Mode: NativeAWS, Endpoint: peer.URL})
	baselineCLI := s.runner.Stats().SpawnedTotal
	get := func(name, region, expected string) {
		t.Helper()
		value, err := s.AthenaWorkgroupDetail(ctx, row, name, &region)
		raw, _ := json.Marshal(value)
		if err != nil || string(raw) != expected {
			t.Fatalf("detail mismatch %s / %v", raw, err)
		}
	}
	const primary = `{"name":"primary","state":"DISABLED","output_location":"s3://fixture/workgroup/","details_loaded":true}`
	get("primary", "eu-west-1", primary)
	get("primary", "eu-west-1", primary)
	if calls.Load() != 1 {
		t.Fatal("same account, region and name did not hit cache", calls.Load())
	}
	get("primary", "eu-west-2", primary)
	for range 2 {
		get("unset", "eu-west-1", `{"name":"unset","state":"ENABLED","details_loaded":true}`)
	}
	if calls.Load() != 4 {
		t.Fatal("regions or output-location absence altered baseline caching", calls.Load())
	}
	if _, err := s.AthenaWorkgroupDetail(ctx, row, "invalid group", nil); err == nil || calls.Load() != 4 {
		t.Fatal("invalid workgroup reached AWS", err, calls.Load())
	}
	if _, err := s.AthenaWorkgroupDetail(ctx, row, "denied", nil); err == nil || calls.Load() != 5 {
		t.Fatal("provider error was not preserved", err, calls.Load())
	}
	if s.runner.Stats().SpawnedTotal != baselineCLI {
		t.Fatal("valid native results or genuine AWS denial launched redundant CLI")
	}
}
