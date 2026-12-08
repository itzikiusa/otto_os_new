package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"otto/internal/access"
	"otto/internal/secrets"
	"otto/internal/spa"
	"otto/internal/state"
)

func TestIntegratedJenkinsSavedBuildHeaderAndCounts(t *testing.T) {
	root := os.Getenv("OTTO_TEST_CI_ACTIVE_ROOT")
	if root == "" {
		t.Skip("set OTTO_TEST_CI_ACTIVE_ROOT to the pinned first-party CI fixture")
	}
	pkg, ok := spa.NewFirstPartyPluginUI(root).ResolveActive("ci")
	if !ok || pkg.Worker.SHA256 != "c8b75c117b6ed77b65451f05a9f95b193dd6fa248e9e2112613e5e1bae61ba9f" {
		t.Fatal("CI proof requires the exact verified rc.19 worker")
	}

	const id = "01M93TV93P8HM2QKG2Z3G8F0D1"
	const blockedID = "01M93TV93P8HM2QKG2Z3G8F0D2"
	const savedToken = "jenkins-fixture-header-secret-a8fff"
	const passwordValue = "fixture-private-password-value"
	const inlineValue = "fixture-private-inline-value"
	const jsonValue = "fixture-private-json-value"
	const quotedValue = "fixture-private-quoted-value"
	probes := &jenkinsStatusProbeSecrets{SecretStore: secrets.NewFileStore(t.TempDir()), ref: "jenkins-" + id}
	if err := probes.Put(probes.ref, savedToken); err != nil {
		t.Fatal(err)
	}
	f := integrated(t, func(_ *state.Store, options *BootOptions) {
		options.Secrets = probes
		options.Environment = append(options.Environment, "OTTO_FIRST_PARTY_PLUGIN_DIR="+root)
	})
	viewer, bearer := seedAccount(t, f, "fixture-ci-header-reader", false)
	_, denied := seedAccount(t, f, "fixture-ci-header-denied", false)
	if err := f.app.grants.SetGrants(context.Background(), viewer.ID,
		[]access.Grant{{Feature: access.Ci, Capability: access.View}}); err != nil {
		t.Fatal(err)
	}

	var headers, counts, stages atomic.Int32
	const jobPath = "/jenkins/job/team/job/feature%252Fx/"
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, k, ok := r.BasicAuth()
		if !ok || u != "fixture-ci" || k != savedToken || r.Method != "GET" ||
			r.Header.Get("Cookie") != "" || r.Header.Get("Jenkins-Crumb") != "" || r.UserAgent() != "Otto-Jenkins/1.0" {
			t.Error("build header lost the host-owned Jenkins authentication profile")
		}
		if !strings.HasPrefix(r.URL.EscapedPath(), jobPath) {
			t.Errorf("Jenkins lost the saved branch's double-encoded path: %q", r.URL.EscapedPath())
			w.WriteHeader(http.StatusNotFound)
			return
		}
		number, endpoint, _ := strings.Cut(strings.TrimPrefix(r.URL.EscapedPath(), jobPath), "/")
		switch endpoint {
		case "api/json":
			headers.Add(1)
			const want = "number,result,building,timestamp,duration,estimatedDuration,displayName," +
				"actions[_class,causes[shortDescription],parameters[_class,name,value],lastBuiltRevision[SHA1,branch[name]]]"
			if r.URL.Query().Get("tree") != want {
				t.Errorf("wrong build header field selection %q", r.URL.RawQuery)
			}
			actions := []any{
				map[string]any{"lastBuiltRevision": map[string]any{"SHA1": "library-revision", "branch": []any{map[string]string{"name": "library"}}}},
				map[string]any{
					"causes": []any{map[string]string{"shortDescription": "Started by fixture user"}},
					"parameters": []any{
						map[string]any{"_class": "hudson.model.PasswordParameterValue", "name": "PASSWORD", "value": passwordValue},
						map[string]any{"_class": "hudson.model.StringParameterValue", "name": "CONFIG", "value": "phase=lint token=" + inlineValue},
						map[string]any{"name": "OPTIONS", "value": map[string]any{"api_key": jsonValue, "controller_echo": "echo " + savedToken, "retry": 2}},
						map[string]any{"name": "ENCODED", "value": fmt.Sprintf("fixture %q remains", `{"pwd":"`+quotedValue+`","on":true}`)},
						map[string]any{"name": "CUTOFF", "value": json.Number("9007199254740993")},
					},
					"lastBuiltRevision": map[string]any{"SHA1": "build-revision", "branch": []any{map[string]string{"name": "origin/feature/x"}}},
				},
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"number": json.Number(number), "result": "FAILURE", "timestamp": 6,
				"duration": 12, "estimatedDuration": 60, "displayName": "#" + number, "actions": actions})
		case "testReport/api/json":
			counts.Add(1)
			if r.URL.Query().Get("tree") != "failCount,passCount,skipCount" {
				t.Errorf("header requested test detail or wrong fields: %q", r.URL.RawQuery)
			}
			switch number {
			case "42":
				_, _ = io.WriteString(w, `{"failCount":2,"passCount":41,"skipCount":3}`)
			case "43":
				w.WriteHeader(http.StatusNotFound)
			case "45":
				w.WriteHeader(http.StatusForbidden)
			default:
				t.Errorf("unexpected test counts for build %q", number)
				w.WriteHeader(http.StatusBadRequest)
			}
		case "stages/tree":
			stages.Add(1)
			if number == "43" {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			_, _ = io.WriteString(w, `{"data":{"stages":[{"id":"3","name":"Build","state":"FAILURE","startTimeMillis":8,"totalDurationMillis":20}]}}`)
		default:
			t.Errorf("Jenkins received an unexpected build header operation %q", endpoint)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer origin.Close()
	seedJenkinsSavedController(t, f, id, "Saved build header", origin.URL+"/jenkins/", &probes.ref, 1)
	seedJenkinsSavedController(t, f, blockedID, "Build header private refused", origin.URL+"/jenkins/", &probes.ref, 0)
	get := func(controller, auth, query string) *httptest.ResponseRecorder {
		return call(t, f.app.handler, "GET", jenkinsControllersRoute+"/"+controller+"/build?"+query, "", auth, nil)
	}
	const normal = "job=team%2Ffeature%252Fx&mode=header"
	status(t, get(id, "", normal+"&number=42&tests=counts"), http.StatusUnauthorized)
	status(t, get(id, denied, normal+"&number=42&tests=counts"), http.StatusForbidden)
	status(t, get(blockedID, bearer, normal+"&number=42&tests=counts"), http.StatusBadRequest)
	status(t, get(id, bearer, normal+"&number=invalid"), http.StatusBadRequest)
	status(t, get(id, bearer, normal+"&number=42&tests=full"), http.StatusNotImplemented)
	if headers.Load()+counts.Load()+stages.Load()+probes.reads.Load() != 0 {
		t.Fatal("unauthorized, invalid or unsupported build header resolved credentials or contacted Jenkins")
	}

	read := func(query string) jenkinsHeaderView {
		t.Helper()
		response := get(id, bearer, query)
		status(t, response, http.StatusOK)
		for _, secret := range []string{savedToken, passwordValue, inlineValue, jsonValue, quotedValue} {
			if strings.Contains(response.Body.String(), secret) {
				t.Fatal("unredacted provider data escaped into the installed CI build header")
			}
		}
		var result jenkinsHeaderView
		if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}

	view := read(normal + "&number=42&tests=counts")
	if view.Detail.Number != 42 || view.Detail.DisplayName != "#42" || view.Detail.DurationMS != 12 ||
		view.Detail.EstimatedDuration != 60 || view.Detail.Revision == nil || *view.Detail.Revision != "build-revision" ||
		view.Detail.Branch == nil || *view.Detail.Branch != "origin/feature/x" || view.Detail.ExtrasLoaded ||
		view.Detail.Changes == nil || view.Detail.Artifacts == nil || len(view.Detail.Causes) != 1 ||
		view.Detail.Causes[0] != "Started by fixture user" || view.Detail.Result == nil || *view.Detail.Result != "FAILURE" {
		t.Fatalf("incorrect reopened Build tab header: %+v", view.Detail)
	}
	params := view.Detail.Parameters
	if len(params) != 5 || !params[0].Secret || len(params[0].Value) != 0 ||
		string(params[1].Value) != `"phase=lint token=[redacted]"` ||
		string(params[2].Value) != `{"api_key":"[redacted]","controller_echo":"echo [redacted]","retry":2}` ||
		!strings.Contains(string(params[3].Value), "[redacted]") ||
		string(params[4].Value) != "9007199254740993" {
		t.Fatal("incorrect Jenkins parameter redaction or typed-value reconstruction")
	}
	if view.Tests == nil || view.Tests.Passed != 41 || view.Tests.Failed != 2 || view.Tests.Skipped != 3 ||
		view.Tests.FailuresLoaded == nil || *view.Tests.FailuresLoaded || view.Tests.NextSuiteOffset == nil ||
		*view.Tests.NextSuiteOffset != 0 || view.Tests.Failures == nil || len(view.Tests.Failures) != 0 ||
		view.TestsError != nil || view.StagesError != nil ||
		string(view.Stages) != `{"source":"graph_view","stages":[{"id":"3","name":"Build","status":"failure","start_ms":8,"duration_ms":20,"children":[]}]}` {
		t.Fatalf("incorrect installed header summary or stage response: %+v", view)
	}

	noReport := read(normal + "&number=43")
	if noReport.Detail.Number != 43 || noReport.Tests != nil || noReport.TestsError != nil ||
		noReport.StagesError == nil || string(noReport.Stages) != `{"source":"none","stages":[]}` {
		t.Fatalf("missing report and failed stage must preserve the header: %+v", noReport)
	}
	suppressed := read(normal + "&number=44&tests=none")
	if suppressed.Detail.Number != 44 || suppressed.Tests != nil || suppressed.TestsError != nil || suppressed.StagesError != nil {
		t.Fatalf("explicit test suppression changed the header or stages: %+v", suppressed)
	}
	failedCounts := read(normal + "&number=45&tests=counts")
	if failedCounts.Detail.Number != 45 || failedCounts.Tests != nil || failedCounts.TestsError == nil || failedCounts.StagesError != nil {
		t.Fatalf("failed counts must preserve the header and stages: %+v", failedCounts)
	}
	if headers.Load() != 4 || counts.Load() != 3 || stages.Load() != 4 || probes.reads.Load() != 4 {
		t.Fatalf("wanted 4 header GETs, 3 counts, 4 stages, and 4 token reads; got %d/%d/%d/%d",
			headers.Load(), counts.Load(), stages.Load(), probes.reads.Load())
	}
}
