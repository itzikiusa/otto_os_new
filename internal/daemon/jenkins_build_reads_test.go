package daemon

import (
	"context"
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

func TestIntegratedJenkinsUnsupportedBuildViewsBeforeSecretOrOrigin(t *testing.T) {
	const controller = "01M93TV93P8HM2QKG2Z3G8F0C0"
	ref := "jenkins-" + controller
	vault := &jenkinsStatusProbeSecrets{SecretStore: secrets.NewFileStore(t.TempDir()), ref: ref}
	if err := vault.Put(ref, "fixture-disabled-builds-token"); err != nil {
		t.Fatal(err)
	}
	empty := t.TempDir()
	f := integrated(t, func(_ *state.Store, options *BootOptions) {
		options.Secrets = vault
		options.Environment = append(options.Environment, "OTTO_FIRST_PARTY_PLUGIN_DIR="+empty)
	})
	_, token := seedAccount(t, f, "fixture-builds-disabled-owner", true)
	var originHits atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { originHits.Add(1) }))
	defer peer.Close()
	seedJenkinsSavedController(t, f, controller, "CI builds unavailable", peer.URL+"/jenkins/", &ref, 1)
	base := jenkinsControllersRoute + "/" + controller
	request := func(suffix string) *httptest.ResponseRecorder {
		return call(t, f.app.handler, "GET", base+suffix, "", token, nil)
	}
	unsupported := []string{
		"/build?job=project&number=42",
		"/build?job=project&number=42&mode=header&tests=full",
		"/build?job=project&number=42&mode=tests",
		"/build?job=project&number=42&mode=extras",
		"/job?job=project&include_causes=true",
	}
	for _, path := range unsupported {
		reply := request(path)
		status(t, reply, http.StatusNotImplemented)
		requireJenkinsWire(t, reply, `{"code":"not_implemented","message":"The installed CI runtime does not support this Jenkins build view."}`)
	}
	for _, path := range []string{"/job?job=project", "/job?job=project&probe_only=true", "/build?job=project&number=42&mode=stages", "/build?job=project&number=42&mode=header&tests=counts", "/build?job=project&number=42&mode=live"} {
		reply := request(path)
		status(t, reply, http.StatusBadGateway)
		requireJenkinsWire(t, reply, `{"code":"upstream","message":"upstream: The installed CI worker is unavailable."}`)
	}
	if originHits.Load() != 0 || vault.reads.Load() != 0 {
		t.Fatal("unavailable build mode or package reached Jenkins or resolved the saved token")
	}
}

func TestIntegratedJenkinsSavedJobBuildListAndStagesInstalled(t *testing.T) {
	root := os.Getenv("OTTO_TEST_CI_ACTIVE_ROOT")
	if root == "" {
		t.Skip("set OTTO_TEST_CI_ACTIVE_ROOT to the pinned first-party CI fixture")
	}
	packageUI, ok := spa.NewFirstPartyPluginUI(root).ResolveActive("ci")
	if !ok || packageUI.Worker.SHA256 != "c8b75c117b6ed77b65451f05a9f95b193dd6fa248e9e2112613e5e1bae61ba9f" {
		t.Fatal("CI proof requires the exact verified rc.19 worker")
	}
	const id = "01M93TV93P8HM2QKG2Z3G8F0C1"
	const blocked = "01M93TV93P8HM2QKG2Z3G8F0C2"
	const secret = "fixture-build-reader-token"
	const passwordDefault = "fixture-password-default-hidden"
	ref := "jenkins-" + id
	vault := &jenkinsStatusProbeSecrets{SecretStore: secrets.NewFileStore(t.TempDir()), ref: ref}
	if err := vault.Put(ref, secret); err != nil {
		t.Fatal(err)
	}
	f := integrated(t, func(_ *state.Store, options *BootOptions) {
		options.Secrets = vault
		options.Environment = append(options.Environment, "OTTO_FIRST_PARTY_PLUGIN_DIR="+root)
	})
	viewer, token := seedAccount(t, f, "fixture-build-viewer", false)
	_, denied := seedAccount(t, f, "fixture-build-denied", false)
	if err := f.app.grants.SetGrants(context.Background(), viewer.ID,
		[]access.Grant{{Feature: access.Ci, Capability: access.View}}); err != nil {
		t.Fatal(err)
	}

	const encodedJob = "/jenkins/job/team/job/feature%252Fx/"
	var hits, graphHits, stageViewHits atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		username, credential, ok := r.BasicAuth()
		if r.Method != "GET" || !ok || username != "fixture-ci" || credential != secret ||
			r.Header.Get("Cookie") != "" || r.Header.Get("Jenkins-Crumb") != "" || r.UserAgent() != "Otto-Jenkins/1.0" {
			t.Error("Jenkins build reads lost guarded host-owned Basic authentication")
		}
		switch r.URL.EscapedPath() {
		case encodedJob + "api/json":
			switch r.URL.Query().Get("tree") {
			case "builds[number,result,building,timestamp,duration]{0,30}":
				_, _ = io.WriteString(w, `{"builds":[{"number":42,"result":"SUCCESS","timestamp":6,"duration":12},{"number":41,"building":true}]}`)
			case "property[parameterDefinitions[name,type,description,defaultParameterValue[value],choices]]":
				_, _ = io.WriteString(w, `{"property":[{"parameterDefinitions":[{"name":"clear","type":"BooleanParameterDefinition","description":"Clear cache","defaultParameterValue":{"value":false}},{"name":"pwd","type":"PasswordParameterDefinition","defaultParameterValue":{"value":"`+passwordDefault+`"}},{"name":"region","type":"ChoiceParameterDefinition","choices":["east",false,"west"]}]}]}`)
			default:
				t.Errorf("incorrect Jenkins job field selection %q", r.URL.RawQuery)
				w.WriteHeader(http.StatusBadRequest)
			}
		case encodedJob:
			if r.URL.RawQuery != "" {
				t.Errorf("HTML permission probe gained a query: %q", r.URL.RawQuery)
			}
			_, _ = io.WriteString(w, `<a href="build?delay=0sec">Build now</a>`)
		case "/jenkins/job/probe-denied/":
			w.WriteHeader(http.StatusForbidden)
		case encodedJob + "42/stages/tree":
			graphHits.Add(1)
			_, _ = io.WriteString(w, `{"data":{"stages":[{"id":"3","name":"Build","state":"SUCCESS","startTimeMillis":8,"totalDurationMillis":20,"children":[{"id":"4","name":"Unit","state":"RUNNING","startTimeMillis":9,"totalDurationMillis":2}]}]}}`)
		case encodedJob + "43/stages/tree":
			graphHits.Add(1)
			w.WriteHeader(http.StatusNotFound)
		case encodedJob + "43/wfapi/describe":
			stageViewHits.Add(1)
			_, _ = io.WriteString(w, `{"stages":[{"id":"4","name":"Test","status":"IN_PROGRESS","startTimeMillis":9,"durationMillis":3}]}`)
		default:
			t.Errorf("unexpected Jenkins build request %q", r.URL.EscapedPath())
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer peer.Close()
	seedJenkinsSavedController(t, f, id, "Saved CI builds", peer.URL+"/jenkins/", &ref, 1)
	seedJenkinsSavedController(t, f, blocked, "Private CI refused", peer.URL+"/jenkins/", &ref, 0)
	get := func(ctrl, path, token string) *httptest.ResponseRecorder {
		return call(t, f.app.handler, "GET", jenkinsControllersRoute+"/"+ctrl+path, "", token, nil)
	}
	const job = "job=team%2Ffeature%252Fx"
	status(t, get(id, "/job?"+job, ""), http.StatusUnauthorized)
	status(t, get(id, "/build?"+job+"&number=42&mode=stages", denied), http.StatusForbidden)
	status(t, get(id, "/build?"+job+"&number=42&mode=header&tests=counts", denied), http.StatusForbidden)
	status(t, get(id, "/build?"+job+"&number=42&mode=header&tests=full", token), http.StatusNotImplemented)
	status(t, get(blocked, "/job?"+job, token), http.StatusBadRequest)
	status(t, get(id, "/job?job=team%2F..%2Ffeature", token), http.StatusBadRequest)
	status(t, get(id, "/build?"+job+"&number=not-a-number&mode=stages", token), http.StatusBadRequest)
	if hits.Load() != 0 || vault.reads.Load() != 0 {
		t.Fatal("invalid, disabled, or unauthorized builds resolved a secret or reached the origin")
	}

	view := get(id, "/job?"+job, token)
	status(t, view, http.StatusOK)
	if strings.Contains(view.Body.String(), passwordDefault) {
		t.Fatal("Jenkins password default escaped the host's parameter filter")
	}
	requireJenkinsWire(t, view, `{"builds":[{"number":42,"result":"SUCCESS","building":false,"timestamp":6,"duration_ms":12},{"number":41,"result":null,"building":true,"timestamp":0,"duration_ms":0}],"parameters":[{"name":"clear","kind":"boolean","description":"Clear cache","default":false},{"name":"pwd","kind":"password","description":""},{"name":"region","kind":"choice","description":"","choices":["east","west"]}],"can_build":true}`)
	probe := get(id, "/job?"+job+"&probe_only=true", token)
	status(t, probe, http.StatusOK)
	requireJenkinsWire(t, probe, `{"builds":[],"parameters":[],"can_build":true}`)
	probeError := get(id, "/job?job=probe-denied&probe_only=true", token)
	status(t, probeError, http.StatusOK)
	requireJenkinsWire(t, probeError, `{"builds":[],"parameters":[],"can_build":false,"can_build_error":"The saved Jenkins user lacks permission (HTTP 403)."}`)

	graph := get(id, "/build?"+job+"&number=42&mode=stages", token)
	status(t, graph, http.StatusOK)
	requireJenkinsWire(t, graph, `{"stages":{"source":"graph_view","stages":[{"id":"3","name":"Build","status":"success","start_ms":8,"duration_ms":20,"children":[{"id":"4","name":"Unit","status":"running","start_ms":9,"duration_ms":2,"children":[]}]}]},"stages_error":null}`)
	for range 2 {
		stage := get(id, "/build?"+job+"&number=43&mode=stages", token)
		status(t, stage, http.StatusOK)
		requireJenkinsWire(t, stage, `{"stages":{"source":"stage_view","stages":[{"id":"4","name":"Test","status":"running","start_ms":9,"duration_ms":3,"children":[]}]},"stages_error":null}`)
	}
	if all, g, s, key := hits.Load(), graphHits.Load(), stageViewHits.Load(), vault.reads.Load(); all != 9 || g != 2 || s != 2 || key != 6 {
		t.Fatalf("wanted 9 origin reads, two Graph View, two Stage View, six saved-token resolutions; got %d/%d/%d/%d", all, g, s, key)
	}
}
