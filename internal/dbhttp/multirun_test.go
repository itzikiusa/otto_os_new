package dbhttp

import (
	"encoding/json"
	"otto/internal/dbviewer"
	"strings"
	"testing"
	"time"
)

func TestMultiRunHTTPRealRedisPlanStartStatusItemAndOwnership(t *testing.T) {
	_, _, id, call := redisHTTPFixture(t)
	body := `{"statement":"GET :key","targets":[{"connection_id":"` + id + `"}],"params":[{"name":"key","values":["a","b"]}]}`
	response := call("alice", "POST", "/db/multi-run/plan", body)
	if response.Code != 200 {
		t.Fatal(response.Code, response.Body.String())
	}
	var plan dbviewer.MultiRunPlan
	ok(t, json.Unmarshal(response.Body.Bytes(), &plan))
	if len(plan.Runs) != 2 || plan.Runs[0].Statement != `GET "a"` {
		t.Fatal(plan)
	}
	response = call("alice", "POST", "/db/multi-runs", strings.TrimSuffix(body, "}")+`,"plan_hash":"`+plan.PlanHash+`"}`)
	if response.Code != 202 {
		t.Fatal(response.Code, response.Body.String())
	}
	var job dbviewer.MultiRunJobView
	ok(t, json.Unmarshal(response.Body.Bytes(), &job))
	if !job.StopOnError {
		t.Fatal("source default lost")
	}
	deadline := time.Now().Add(time.Second)
	for {
		response = call("alice", "GET", "/db/multi-runs/"+job.ID, "")
		if response.Code != 200 {
			t.Fatal(response.Code, response.Body.String())
		}
		ok(t, json.Unmarshal(response.Body.Bytes(), &job))
		if job.Status == "done" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal(job)
		}
		time.Sleep(time.Millisecond)
	}
	if job.Summary.OK != 2 {
		t.Fatal(job)
	}
	response = call("alice", "GET", "/db/multi-runs/"+job.ID+"/items/0", "")
	if response.Code != 200 || !strings.Contains(response.Body.String(), `"result":`) {
		t.Fatal(response.Code, response.Body.String())
	}
	response = call("bob", "GET", "/db/multi-runs/"+job.ID, "")
	if response.Code != 404 {
		t.Fatal(response.Code, response.Body.String())
	}
	response = call("alice", "POST", "/db/multi-runs/"+job.ID+"/cancel", "")
	if response.Code != 200 {
		t.Fatal(response.Code, response.Body.String())
	}
	response = call("alice", "GET", "/db/multi-runs", "")
	if response.Code != 200 || !strings.Contains(response.Body.String(), job.ID) {
		t.Fatal(response.Code, response.Body.String())
	}
}
func TestMultiRunHTTPExtractionAndAllTargetAdmission(t *testing.T) {
	_, _, id, call := redisHTTPFixture(t)
	for _, tc := range []struct {
		body   string
		status int
		detail string
	}{
		{`{"statement":"GET :v","targets":[{"connection_id":"` + id + `"}],"params":[{"name":"v","values":["x"],"escape":null}]}`, 422, "invalid type: null"},
		{`{"statement":"GET x","targets":[{"connection_id":"` + id + `","cluster_mode":"bad"}]}`, 422, "unknown variant"},
		{`{"statement":"GET x","targets":[{"connection_id":"` + id + `"},{"connection_id":"not-visible"}]}`, 404, "connection"},
		{`{"statement":"GET x","targets":[{"connection_id":"` + id + `"}],"max_rows":[]}`, 422, "expected usize"},
	} {
		response := call("alice", "POST", "/db/multi-run/plan", tc.body)
		if response.Code != tc.status || !strings.Contains(response.Body.String(), tc.detail) {
			t.Fatal(tc.body, response.Code, response.Body.String())
		}
	}
}

func TestMultiRunHTTPNestedSequencesEnumsSinceAndFreshItemRole(t *testing.T) {
	h, _, id, call := redisHTTPFixture(t)
	// Ordinary Spec/Target/Param derive visitors accept sequences and explicit
	// externally tagged unit enums; normalization must retain source defaults.
	body := `["GET :v",[["` + id + `",null,{"auto":null}]],[ ["v",["x"],{"string":null}] ]]`
	response := call("alice", "POST", "/db/multi-run/plan", body)
	if response.Code != 200 || !strings.Contains(response.Body.String(), `GET \"x\"`) {
		t.Fatal(response.Code, response.Body.String())
	}
	response = call("alice", "POST", "/db/multi-runs", `{"statement":"GET x","targets":[{"connection_id":"`+id+`"}]}`)
	if response.Code != 202 {
		t.Fatal(response.Code, response.Body.String())
	}
	var job dbviewer.MultiRunJobView
	ok(t, json.Unmarshal(response.Body.Bytes(), &job))
	response = call("alice", "GET", "/db/multi-runs/"+job.ID+"?since=18446744073709551615&unknown=a;b&x=%zz", "")
	if response.Code != 200 || strings.Contains(response.Body.String(), `"partial":true`) {
		t.Fatal(response.Code, response.Body.String())
	}
	for _, q := range []string{"since=1&since=2", "since=18446744073709551616", "since=-1", "since="} {
		response = call("alice", "GET", "/db/multi-runs/"+job.ID+"?"+q, "")
		if response.Code != 400 {
			t.Fatal(q, response.Code, response.Body.String())
		}
	}
	_, e := h.o.Store.Writer.Exec(`UPDATE workspace_members SET role='viewer' WHERE user_id='alice'`)
	ok(t, e)
	response = call("alice", "GET", "/db/multi-runs/"+job.ID+"/items/0", "")
	if response.Code != 403 {
		t.Fatal(response.Code, response.Body.String())
	}
	// Metadata remains owner-visible; fetching retained rows has the fresh role gate.
	response = call("alice", "GET", "/db/multi-runs/"+job.ID, "")
	if response.Code != 200 {
		t.Fatal(response.Code, response.Body.String())
	}
}
