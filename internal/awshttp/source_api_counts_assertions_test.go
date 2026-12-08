package awshttp

import (
	"encoding/json"
	"otto/internal/aws"
	"reflect"
	"strings"
	"testing"
)

// Original source: crates/otto-aws/tests/api.rs::all_regions_spawn_counts_cold_and_cached; source case SHA256 469166e842f3e828f70d47ec05c6c89b0daad139689b8634022847f34c1aae56.
func TestOriginalAWSCase110(t *testing.T) {
	cache := aws.NewCredentialCache(nil, nil)
	f := setupWithAWS(t, func(o *aws.Options) { o.Credentials = cache })
	st, a := originalHTTPObject(t, f, "POST", "/aws/accounts", originalHTTPProfile("regions", "regions-spawn"))

	// source-assert: 1
	if st != 201 {
		t.Fatal("regions account create")
	}
	id := a["id"].(string)
	count := func(op string) int {
		n := 0
		for _, l := range strings.Split(originalHTTPCalls(t, f), "\n") {
			if strings.Contains(l, "PROFILE=regions-spawn ") && strings.Contains(l, op) {
				n++
			}
		}
		return n
	}
	exportsAfterCreate := count("ARGS=configure export-credentials")
	uri := "/aws/accounts/" + id + "/ec2/instances?region=all"
	st, v := originalHTTPObject(t, f, "GET", uri, "")

	// source-assert: 2
	if st != 200 {
		t.Fatal("cold all-regions spawn bound")
	}

	// source-assert: 3
	if len(v["instances"].([]any)) != 3 {
		t.Fatal("cold all-regions spawn bound")
	}

	// source-assert: 4
	if count("ARGS=ec2 describe-regions") != 1 {
		t.Fatal("cold all-regions spawn bound")
	}

	// source-assert: 5
	if count("ARGS=ec2 describe-instances") != 3 {
		t.Fatal("cold all-regions spawn bound")
	}

	// source-assert: 6
	if count("ARGS=configure export-credentials") > exportsAfterCreate+1 {
		t.Fatal("cold all-regions spawn bound")
	}
	exported := false
	for _, l := range strings.Split(originalHTTPCalls(t, f), "\n") {
		if strings.Contains(l, "PROFILE=regions-spawn ") && strings.Contains(l, "AKID=ASIAEXPORTEDEXAMPLE") && strings.Contains(l, "ARGS=ec2 describe-instances") {
			exported = true
		}
	}

	// source-assert: 7
	if !exported {
		t.Fatal("exported credentials reach regional calls")
	}
	before := len(strings.Split(strings.TrimSuffix(originalHTTPCalls(t, f), "\n"), "\n"))
	st, v2 := originalHTTPObject(t, f, "GET", uri, "")

	// source-assert: 8
	if st != 200 {
		t.Fatal("cached region status")
	}

	// source-assert: 9
	if !reflect.DeepEqual(v2, v) {
		t.Fatal("cached whole-answer equality")
	}
	newForProfile := 0
	for _, l := range strings.Split(strings.TrimSuffix(originalHTTPCalls(t, f), "\n"), "\n")[before:] {
		if strings.Contains(l, "PROFILE=regions-spawn ") {
			newForProfile++
		}
	}

	// source-assert: 10
	if newForProfile != 0 {
		t.Fatal("cache creates no children")
	}
	cache.Evict(id)
	exportsBefore := count("ARGS=configure export-credentials")
	st, _ = originalHTTPValue(t, f, "GET", uri+"&state=running", "")

	// source-assert: 11
	if st != 200 {
		t.Fatal("new region filter status")
	}

	// source-assert: 12
	if count("ARGS=configure export-credentials") != exportsBefore+1 {
		t.Fatal("single-flight export across concurrent regions")
	}

	// source-assert: 13
	if count("ARGS=ec2 describe-regions") != 1 {
		t.Fatal("region inventory cached")
	}

	// source-assert: 14
	if count("ARGS=ec2 describe-instances") != 6 {
		t.Fatal("new-filter per-region calls")
	}

}

// Original source: crates/otto-aws/tests/api.rs::cli_stats_count_spawns; source case SHA256 29006320a18c27e01f1c9d5ee27d935d921ed70f9c6c83c2b28d1d47e5cac1a1.
func TestOriginalAWSCase111(t *testing.T) {
	f := setup(t)
	before := f.svc.CLIStats().SpawnedTotal
	_, a := originalHTTPObject(t, f, "POST", "/aws/accounts", originalHTTPProfile("stats", "stats-profile"))
	id := a["id"].(string)
	st, _ := originalHTTPValue(t, f, "POST", "/aws/accounts/"+id+"/test", "")

	// source-assert: 1
	if st != 200 {
		t.Fatal("stats account test status")
	}
	stats := f.svc.CLIStats()

	// source-assert: 2
	if stats.SpawnedTotal < before+2 {
		t.Fatal("export/identity children counted")
	}

	// source-assert: 3
	if stats.Running > stats.MaxConcurrent {
		t.Fatal("live children bounded")
	}

}

// Original source: crates/otto-aws/tests/api.rs::s3_text_preview_is_a_single_spawn; source case SHA256 72c857b4f545ed71ed42f613a8596a51f938ef1cba8d1e0e8b0d891af01039c3.
func TestOriginalAWSCase112(t *testing.T) {
	f := setup(t)
	_, a := originalHTTPObject(t, f, "POST", "/aws/accounts", originalHTTPProfile("preview", "preview-profile"))
	id := a["id"].(string)
	st, p := originalHTTPObject(t, f, "GET", "/aws/accounts/"+id+"/s3/buckets/logs-prod/preview?key=logs/app.log", "")

	// source-assert: 1
	if st != 200 {
		t.Fatal("single-spawn preview value")
	}

	// source-assert: 2
	if p["text"] != "hello world" {
		t.Fatal("single-spawn preview value")
	}

	// source-assert: 3
	if p["size"] != json.Number("11") {
		t.Fatal("single-spawn preview value")
	}

	// source-assert: 4
	if p["truncated"] != false {
		t.Fatal("single-spawn preview value")
	}
	log := originalHTTPCalls(t, f)
	mine := func(op string) int {
		n := 0
		for _, l := range strings.Split(log, "\n") {
			if strings.Contains(l, "PROFILE=preview-profile ") && strings.Contains(l, op) {
				n++
			}
		}
		return n
	}

	// source-assert: 5
	if mine("ARGS=s3api get-object") != 1 {
		t.Fatal("one ranged get-object")
	}

	// source-assert: 6
	if mine("ARGS=s3api head-object") != 0 {
		t.Fatal("no head-object for texty key")
	}

}
