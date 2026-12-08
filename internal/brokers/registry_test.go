package brokers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"otto/internal/core"
)

func registryHTTPFixture(t *testing.T, handler http.HandlerFunc) (*SchemaRegistry, *atomic.Int32) {
	t.Helper()
	hits := new(atomic.Int32)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1); handler(w, r) }))
	t.Cleanup(server.Close)
	// Source's own loopback tests construct this exact private, tunnel-guard
	// exception around a no-proxy real HTTP client; this grants no production API.
	registry := newSchemaRegistry(server.URL, server.Client(), true, nil)
	t.Cleanup(registry.Close)
	return registry, hits
}

func TestSourceRegistryDistinctFailuresStayBounded(t *testing.T) {
	reg := newSchemaRegistry("http://unused.invalid", &http.Client{}, true, nil)
	defer reg.Close()
	for id := int32(0); id < 1024; id++ {
		reg.rememberFailure(id, time.Minute, core.Error{Kind: core.Upstream, Detail: "unknown schema"})
	}
	reg.mu.Lock()
	count := len(reg.negative)
	reg.mu.Unlock()
	if count > 512 {
		t.Fatal(count)
	}
	if reg.negativeHit(1023) == nil {
		t.Fatal("recent failure was lost")
	}
	reg.mu.Lock()
	reg.negative[2048] = registryFailure{until: time.Now(), message: "expired"}
	reg.mu.Unlock()
	reg.rememberFailure(2049, time.Minute, core.Error{Kind: core.Upstream, Detail: "new failure"})
	reg.mu.Lock()
	_, exists := reg.negative[2048]
	reg.mu.Unlock()
	if exists {
		t.Fatal("unvisited expired ID retained")
	}
}

func TestSourceRegistryVersionHistoryDoesNotFetchBodies(t *testing.T) {
	reg, hits := registryHTTPFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/subjects/history/versions" {
			t.Error(r.URL.Path)
			http.Error(w, "unexpected", 500)
			return
		}
		versions := make([]int, 100)
		for i := range versions {
			versions[i] = i + 1
		}
		json.NewEncoder(w).Encode(versions)
	})
	versions, err := reg.SubjectVersions(context.Background(), "history")
	if err != nil || len(versions) != 100 {
		t.Fatal(len(versions), err)
	}
	if versions[0].Version != 1 || versions[99].Version != 100 || hits.Load() != 1 {
		t.Fatal(versions, hits.Load())
	}
}

func TestSourceRegistryNegativeAndPositiveCaches(t *testing.T) {
	reg, hits := registryHTTPFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/schemas/ids/1" {
			fmt.Fprint(w, `{"schema":"\"string\""}`)
		} else {
			http.Error(w, `{"error_code":40403}`, 404)
		}
	})
	ctx := context.Background()
	if _, err := reg.ParsedSchemaByID(ctx, 7); err == nil {
		t.Fatal("unknown id")
	}
	if hits.Load() != 1 {
		t.Fatal(hits.Load())
	}
	for i := 0; i < 5; i++ {
		if _, err := reg.ParsedSchemaByID(ctx, 7); err == nil || !strings.Contains(err.Error(), "404") {
			t.Fatal(err)
		}
	}
	if hits.Load() != 1 {
		t.Fatal("failed id retried", hits.Load())
	}
	reg.mu.Lock()
	reg.negative[7] = registryFailure{until: time.Now(), message: "stale"}
	reg.mu.Unlock()
	if _, err := reg.SchemaByID(ctx, 7); err == nil {
		t.Fatal("expired id unexpectedly succeeded")
	}
	if hits.Load() != 2 {
		t.Fatal(hits.Load())
	}
	got := reg.ParsedSchemasByIDs(ctx, []int32{1, 7})
	if got[1] == nil || got[7] != nil {
		t.Fatal(got)
	}
	if hits.Load() != 3 {
		t.Fatal(hits.Load())
	}
	again := reg.ParsedSchemasByIDs(ctx, []int32{1, 7})
	if len(again) != 1 || hits.Load() != 3 {
		t.Fatal(again, hits.Load())
	}
}

func TestSourceRegistrySchemaIDsResolveConcurrently(t *testing.T) {
	var active, maxActive atomic.Int32
	reg, _ := registryHTTPFixture(t, func(w http.ResponseWriter, r *http.Request) {
		n := active.Add(1)
		defer active.Add(-1)
		for old := maxActive.Load(); n > old && !maxActive.CompareAndSwap(old, n); old = maxActive.Load() {
		}
		time.Sleep(300 * time.Millisecond)
		w.WriteHeader(404)
	})
	ids := []int32{100, 101, 102, 103, 104, 105, 106, 107}
	start := time.Now()
	got := reg.ParsedSchemasByIDs(context.Background(), ids)
	if len(got) != 0 {
		t.Fatal(got)
	}
	if elapsed := time.Since(start); elapsed >= 1500*time.Millisecond {
		t.Fatal(elapsed)
	}
	reg.mu.Lock()
	count := len(reg.negative)
	reg.mu.Unlock()
	if count != 8 || maxActive.Load() != 8 {
		t.Fatal(count, maxActive.Load())
	}
}

func TestRegistrySubjectsDetailCompatibilityAndStrictResponses(t *testing.T) {
	reg, hits := registryHTTPFixture(t, func(w http.ResponseWriter, r *http.Request) {
		user, password, ok := r.BasicAuth()
		if !ok || user != "fixture-user" || password != "fixture-pass" {
			t.Error("basic auth changed")
		}
		switch r.RequestURI {
		case "/subjects":
			fmt.Fprint(w, `["z","a/b","broken"]`)
		case "/subjects/z/versions/latest":
			fmt.Fprint(w, `{"subject":"z","version":2,"id":4,"schema":"\"string\"","schemaType":"AVRO"}`)
		case "/subjects/a/b/versions/latest":
			fmt.Fprint(w, `{"subject":"a/b","version":1,"id":3,"schema":"\"int\""}`)
		case "/subjects/broken/versions/latest":
			w.WriteHeader(500)
		case "/subjects/a%2Fb/versions":
			fmt.Fprint(w, `[3,1,3,-1]`)
		case "/subjects/a%2Fb/versions/latest":
			fmt.Fprint(w, `["a/b",1,3,"\"int\"",null]`)
		case "/compatibility/subjects/a%2Fb/versions/latest":
			if r.Method != "POST" {
				t.Error(r.Method)
			}
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			if !reflect.DeepEqual(body, map[string]any{"schema": "\"int\""}) {
				t.Error(body)
			}
			fmt.Fprint(w, `{"is_compatible":true}`)
		default:
			t.Error(r.Method, r.RequestURI)
			w.WriteHeader(500)
		}
	})
	password := "fixture-pass"
	reg.auth = &registryAuth{username: "fixture-user", password: &password}
	ctx := context.Background()
	subjects, err := reg.Subjects(ctx)
	if err != nil || len(subjects) != 2 || subjects[0].Subject != "a/b" || subjects[0].SchemaType != "AVRO" || subjects[1].Subject != "z" {
		t.Fatal(subjects, err)
	}
	before := hits.Load()
	again, err := reg.Subjects(ctx)
	if err != nil || !reflect.DeepEqual(subjects, again) || hits.Load() != before {
		t.Fatal(again, err, hits.Load())
	}
	versions, err := reg.SubjectVersions(ctx, "a/b")
	if err != nil || !reflect.DeepEqual(versions, []SchemaVersion{{Version: -1}, {Version: 1}, {Version: 3}}) {
		t.Fatal(versions, err)
	}
	detail, err := reg.SubjectVersionDetail(ctx, "a/b", "latest")
	if err != nil || detail.Subject != "a/b" || detail.SchemaType != "AVRO" {
		t.Fatal(detail, err)
	}
	compatible, err := reg.CheckCompatibility(ctx, "a/b", CompatCheckReq{Schema: `"int"`})
	if err != nil || !compatible.Compatible || len(compatible.Messages) != 0 || compatible.Messages == nil {
		t.Fatal(compatible, err)
	}
}

func TestRegistryDirectGuardAndCredentialsPolicy(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1); fmt.Fprint(w, `{"schema":"\"string\""}`) }))
	defer server.Close()
	reg, err := NewSchemaRegistry(server.URL, nil, nil, false, nil, RegistryOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer reg.Close()
	if _, err = reg.SchemaByID(context.Background(), 1); err == nil || !strings.HasPrefix(err.Error(), "forbidden: schema registry blocked:") {
		t.Fatal(err)
	}
	if hits.Load() != 0 {
		t.Fatal("guard connected to a refused private target")
	}
	reg.mu.Lock()
	negative := len(reg.negative)
	reg.mu.Unlock()
	if negative != 0 {
		t.Fatal("policy refusal cached as registry failure")
	}
	user := "fixture-user"
	if reg, err = NewSchemaRegistry("http://public.example.invalid", &user, nil, false, nil, RegistryOptions{}); err == nil {
		reg.Close()
		t.Fatal("credentials accepted over public HTTP")
	}
}

func TestRegistrySourceReqwestErrorDisplayDoesNotExposeInnerDecodeError(t *testing.T) {
	reg, _ := registryHTTPFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/schemas/ids/2" {
			w.WriteHeader(499)
			return
		}
		fmt.Fprint(w, `{"schema":123}`)
	})
	_, err := reg.SchemaByID(context.Background(), 1)
	want := "upstream: schema registry: error decoding response body for url (" + reg.base + "/schemas/ids/1)"
	if err == nil || err.Error() != want {
		t.Fatal(err, want)
	}
	_, err = reg.SchemaByID(context.Background(), 2)
	if err == nil || err.Error() != "upstream: schema registry returned 499 <unknown status code> for id 2" {
		t.Fatal(err)
	}
}
