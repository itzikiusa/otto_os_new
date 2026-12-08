package daemon

import (
	"context"
	"encoding/base64"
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

func TestJenkinsLiveWorkerDocumentKeepsOnlySafeStatusFields(t *testing.T) {
	auth := jenkinsReadCredentials{username: "fixture", token: "local-fixture-token"}
	basic := base64.StdEncoding.EncodeToString([]byte(auth.username + ":" + auth.token))
	input := `{"number":42,"duration":"99","building":true,"displayName":"local-fixture-\u0074oken ` + basic + `","actions":["drop this"]}`
	got, err := jenkinsLiveWorkerDocument([]byte(input), auth)
	const expected = `{"building":true,"displayName":"********** **********","number":42}`
	if err != nil || string(got) != expected {
		t.Fatal("non-status or unredacted provider fields would reach the worker")
	}
	if _, err := jenkinsLiveWorkerDocument([]byte(`{broken`), auth); err == nil {
		t.Fatal("accepted invalid Jenkins status JSON")
	}
}

func TestIntegratedJenkinsLiveBuildInstalled(t *testing.T) {
	root := os.Getenv("OTTO_TEST_CI_LIVE_ACTIVE_ROOT")
	sha := os.Getenv("OTTO_TEST_CI_LIVE_WORKER_SHA256")
	if root == "" && sha == "" {
		t.Skip("set the isolated selected CI package root and exact live worker SHA")
	}
	testJenkinsLiveBuild(t, root, sha, false)
}

func TestIntegratedJenkinsLiveBuildRC20DeclinesBeforeSecrets(t *testing.T) {
	root := os.Getenv("OTTO_TEST_CI_LIVE_RC20_ROOT")
	if root == "" {
		t.Skip("set the isolated exact RC.20 active package root")
	}
	testJenkinsLiveBuild(t, root, "3cb2174e84c17b7b1b4509f297d32d5abff323b83af484dea379f82ffe159b2e", true)
}

func testJenkinsLiveBuild(t *testing.T, root, expectedWorker string, legacy bool) {
	t.Helper()
	worker, ok := spa.NewFirstPartyPluginUI(root).ResolveActive("ci")
	if !ok || expectedWorker == "" || worker.Worker.SHA256 != expectedWorker {
		t.Fatal("live-build qualification requires the exact pinned CI worker")
	}
	const id = "01M93TV93P8HM2QKG2Z3G8F0E1"
	const blocked = "01M93TV93P8HM2QKG2Z3G8F0E2"
	const secret = "synthetic-live-build-token"
	const job = "job=team%2Ffeature%252Fx&number=42&mode=live"
	const upstream = "/jenkins/job/team/job/feature%252Fx/42/"
	vault := &jenkinsStatusProbeSecrets{SecretStore: secrets.NewFileStore(t.TempDir()), ref: "jenkins-" + id}
	if err := vault.Put(vault.ref, secret); err != nil {
		t.Fatal(err)
	}
	f := integrated(t, func(_ *state.Store, options *BootOptions) {
		options.Secrets = vault
		options.Environment = append(options.Environment, "OTTO_FIRST_PARTY_PLUGIN_DIR="+root)
	})
	viewer, bearer := seedAccount(t, f, "fixture-ci-live-viewer", false)
	_, denied := seedAccount(t, f, "fixture-ci-live-denied", false)
	if err := f.app.grants.SetGrants(context.Background(), viewer.ID,
		[]access.Grant{{Feature: access.Ci, Capability: access.View}}); err != nil {
		t.Fatal(err)
	}

	var phase, reports, stages atomic.Int32
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, token, ok := r.BasicAuth()
		if !ok || user != "fixture-ci" || token != secret || r.Method != http.MethodGet ||
			r.Header.Get("Cookie") != "" || r.Header.Get("Jenkins-Crumb") != "" || r.UserAgent() != "Otto-Jenkins/1.0" {
			t.Error("live build lost guarded host-owned authentication")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		current := phase.Load()
		switch r.URL.EscapedPath() {
		case upstream + "api/json":
			reports.Add(1)
			if r.URL.Query().Get("tree") != "number,result,building,timestamp,duration,estimatedDuration,displayName" {
				t.Error("live build requested fields beyond the lightweight status projection")
			}
			switch current {
			case 0:
				_, _ = io.WriteString(w, `{"number":42,"result":null,"building":true,"timestamp":7,"duration":12,"estimatedDuration":54,"displayName":"#42"}`)
			case 3:
				w.WriteHeader(http.StatusNotFound)
			default:
				_, _ = io.WriteString(w, `{"number":42,"result":"SUCCESS","building":false,"timestamp":7,"duration":61,"estimatedDuration":54,"displayName":"#42"}`)
			}
		case upstream + "stages/tree":
			stages.Add(1)
			if r.URL.RawQuery != "" {
				t.Error("unexpected live build stage query")
			}
			switch current {
			case 0:
				_, _ = io.WriteString(w, `{"data":{"stages":[{"id":"90","name":"Fixture checks","state":"RUNNING","startTimeMillis":8,"totalDurationMillis":12}]}}`)
			case 2:
				w.WriteHeader(http.StatusServiceUnavailable)
			default:
				_, _ = io.WriteString(w, `{"data":{"stages":[{"id":"90","name":"Fixture checks","state":"SUCCESS","startTimeMillis":8,"totalDurationMillis":61}]}}`)
			}
		default:
			t.Error("live poll fetched reports, logs, extras, or another job")
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer origin.Close()
	seedJenkinsSavedController(t, f, id, "Saved live build", origin.URL+"/jenkins/", &vault.ref, 1)
	seedJenkinsSavedController(t, f, blocked, "Live build private refused", origin.URL+"/jenkins/", &vault.ref, 0)
	request := func(method, controller, token, q string) *httptest.ResponseRecorder {
		return call(t, f.app.handler, method, jenkinsControllersRoute+"/"+controller+"/build?"+q, "", token, nil)
	}
	status(t, request("GET", id, "", job), http.StatusUnauthorized)
	status(t, request("GET", id, denied, job), http.StatusForbidden)
	status(t, request("HEAD", id, bearer, job), http.StatusForbidden)
	status(t, request("GET", blocked, bearer, job), http.StatusBadRequest)
	status(t, request("GET", id, bearer, job+"&mode=stages"), http.StatusBadRequest)
	if legacy {
		status(t, request("GET", id, bearer, job), http.StatusBadGateway)
	}
	if reports.Load()+stages.Load()+vault.reads.Load() != 0 {
		t.Fatal("denied, invalid, or unsupported live view reached credentials or Jenkins")
	}
	if legacy {
		return
	}
	running := request("GET", id, bearer, job)
	status(t, running, http.StatusOK)
	requireJenkinsWire(t, running, `{"detail":{"number":42,"result":null,"building":true,"timestamp":7,"duration_ms":12,"display_name":"#42","estimated_duration_ms":54,"causes":[],"parameters":[],"changes":[],"artifacts":[],"extras_loaded":false},"stages":{"source":"graph_view","stages":[{"id":"90","name":"Fixture checks","status":"running","start_ms":8,"duration_ms":12,"children":[]}]},"tests":null}`)
	phase.Store(1)
	done := request("GET", id, bearer, job+"&tests=full")
	status(t, done, http.StatusOK)
	requireJenkinsWire(t, done, `{"detail":{"number":42,"result":"SUCCESS","building":false,"timestamp":7,"duration_ms":61,"display_name":"#42","estimated_duration_ms":54,"causes":[],"parameters":[],"changes":[],"artifacts":[],"extras_loaded":false},"stages":{"source":"graph_view","stages":[{"id":"90","name":"Fixture checks","status":"success","start_ms":8,"duration_ms":61,"children":[]}]},"tests":null}`)
	phase.Store(2)
	partial := request("GET", id, bearer, job)
	status(t, partial, http.StatusOK)
	if body := partial.Body.String(); !strings.Contains(body, `"result":"SUCCESS"`) ||
		!strings.Contains(body, `"stages":{"source":"none","stages":[]}`) || !strings.Contains(body, `"stages_error":`) {
		t.Fatal("stage failure must not hide the terminal build status")
	}
	phase.Store(3)
	status(t, request("GET", id, bearer, job), http.StatusNotFound)
	if reports.Load() != 4 || stages.Load() != 4 || vault.reads.Load() != 4 {
		t.Fatal("each authorized poll must fetch one build and one stage state with one saved token read")
	}
}
