package daemon

import (
	"context"
	"encoding/json"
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

func seedJenkinsSavedController(t *testing.T, f *bootFixture, id, name, endpoint string, ref *string, allowPrivate int) {
	t.Helper()
	_, err := f.store.Writer.Exec(`INSERT INTO jenkins_controllers
		(id, name, url, username, secret_ref, environment, color, allow_private, created_at, updated_at)
		VALUES (?,?,?,?,?,'staging','royalblue',?,'2026-12-06T13:15:00+02:00','2026-12-06T11:15:00Z')`,
		id, name, endpoint, "fixture-ci", ref, allowPrivate)
	if err != nil {
		t.Fatal(err)
	}
}

func requireJenkinsWire(t *testing.T, rec *httptest.ResponseRecorder, want string) {
	t.Helper()
	if rec.Body.String() != want {
		t.Fatalf("Jenkins wire response\n got: %s\nwant: %s", rec.Body.String(), want)
	}
}

func TestIntegratedJenkinsSavedControllerRegistryReads(t *testing.T) {
	emptyPackages := t.TempDir()
	f := integrated(t, func(_ *state.Store, options *BootOptions) {
		options.Environment = append(options.Environment, "OTTO_FIRST_PARTY_PLUGIN_DIR="+emptyPackages)
	})
	_, root := seedAccount(t, f, "fixture-ci-owner", true)
	reader, readerToken := seedAccount(t, f, "fixture-ci-legacy-reader", false)
	_, ungranted := seedAccount(t, f, "fixture-ci-ungranted", false)
	handler := f.app.handler
	const route = jenkinsControllersRoute
	status(t, call(t, handler, "GET", route, "", "", nil), http.StatusUnauthorized)
	status(t, call(t, handler, "GET", route, "", ungranted, nil), http.StatusForbidden)
	requireJenkinsWire(t, call(t, handler, "GET", route, "", root, nil), "[]")
	if _, err := f.store.Writer.Exec(`INSERT INTO user_feature_grants(user_id,feature,capability) VALUES(?,'jenkins','view')`, reader.ID); err != nil {
		t.Fatal(err)
	}
	const id = "01M93TV93P8HM2QKG2Z3G8F0BY"
	const other = "01M93TV93P8HM2QKG2Z3G8F0BZ"
	ref := "jenkins-fixture-secret-reference"
	seedJenkinsSavedController(t, f, other, "Zebra", "https://ci-second.invalid/", nil, 0)
	seedJenkinsSavedController(t, f, id, "alpha", "https://ci-example.invalid/jenkins/", &ref, 1)
	const alpha = `{"id":"` + id + `","name":"alpha","url":"https://ci-example.invalid/jenkins/","username":"fixture-ci","has_token":true,"environment":"staging","color":"royalblue","allow_private":true,"created_at":"2026-12-06T11:15:00Z","updated_at":"2026-12-06T11:15:00Z"}`
	const zebra = `{"id":"` + other + `","name":"Zebra","url":"https://ci-second.invalid/","username":"fixture-ci","has_token":false,"environment":"staging","color":"royalblue","allow_private":false,"created_at":"2026-12-06T11:15:00Z","updated_at":"2026-12-06T11:15:00Z"}`
	list := call(t, handler, "GET", route, "", readerToken, nil)
	status(t, list, http.StatusOK)
	requireJenkinsWire(t, list, "["+alpha+","+zebra+"]")
	reopen := call(t, handler, "GET", route+"/"+id, "", readerToken, nil)
	status(t, reopen, http.StatusOK)
	requireJenkinsWire(t, reopen, alpha)
	status(t, call(t, handler, "GET", route+"/missing", "", readerToken, nil), http.StatusNotFound)
	status(t, call(t, handler, "GET", route+"/"+id+"/jobs", "", readerToken, nil), http.StatusBadGateway)
	status(t, call(t, handler, "HEAD", route+"/"+id, "", readerToken, nil), http.StatusForbidden)
	status(t, call(t, handler, "HEAD", route+"/"+id, "", root, nil), http.StatusOK)
}

func TestIntegratedJenkinsSavedJobTreeUsesInstalledWorker(t *testing.T) {
	root := os.Getenv("OTTO_TEST_CI_ACTIVE_ROOT")
	if root == "" {
		t.Skip("set OTTO_TEST_CI_ACTIVE_ROOT to the pinned first-party CI fixture")
	}
	packageUI, ok := spa.NewFirstPartyPluginUI(root).ResolveActive("ci")
	if !ok || packageUI.Worker.SHA256 != "c8b75c117b6ed77b65451f05a9f95b193dd6fa248e9e2112613e5e1bae61ba9f" {
		t.Fatal("CI proof requires the exact verified rc.19 worker")
	}
	secretStore := secrets.NewFileStore(t.TempDir())
	f := integrated(t, func(_ *state.Store, options *BootOptions) {
		options.Secrets = secretStore
		options.Environment = append(options.Environment, "OTTO_FIRST_PARTY_PLUGIN_DIR="+root)
	})
	viewer, viewToken := seedAccount(t, f, "fixture-ci-viewer", false)
	_, denied := seedAccount(t, f, "fixture-ci-denied", false)
	if err := f.app.grants.SetGrants(context.Background(), viewer.ID,
		[]access.Grant{{Feature: access.Ci, Capability: access.View}}); err != nil {
		t.Fatal(err)
	}
	const route = jenkinsControllersRoute
	const id = "01M93TV93P8HM2QKG2Z3G8F0BW"
	const blockedID = "01M93TV93P8HM2QKG2Z3G8F0BX"
	const selfID = "01M93TV93P8HM2QKG2Z3G8F0BV"
	const missingTokenID = "01M93TV93P8HM2QKG2Z3G8F0BT"
	const token = "fixture-jenkins-token-0c026ac3"
	ref := "jenkins-" + id
	if err := secretStore.Put(ref, token); err != nil {
		t.Fatal(err)
	}
	var originHits, otherHits atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { otherHits.Add(1) }))
	defer other.Close()
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		originHits.Add(1)
		user, gotToken, ok := r.BasicAuth()
		if !ok || user != "fixture-ci" || gotToken != token || r.Header.Get("Cookie") != "" ||
			r.Header.Get("Jenkins-Crumb") != "" || r.UserAgent() != "Otto-Jenkins/1.0" || r.Method != "GET" {
			t.Error("ordinary Jenkins GET did not keep host-owned authentication and no-cookie behavior")
		}
		const fields = "_class,name,color,lastBuild[number,result,building,timestamp,duration]"
		switch r.URL.EscapedPath() {
		case "/jenkins/api/json":
			if got := r.URL.Query().Get("tree"); got != "jobs["+fields+"]{4,6}" {
				t.Errorf("Jenkins page tree selection = %q", got)
			}
			_, _ = w.Write([]byte(`{"jobs":[{"name":"deploy","_class":"org.jenkinsci.plugins.workflow.job.WorkflowJob","color":"blue","lastBuild":{"number":42,"result":"SUCCESS","timestamp":1765010000000,"duration":1800}},{"name":"pipeline-sentinel"}]}`))
		case "/jenkins/job/team/job/feature%252Fx/api/json":
			if got := r.URL.Query().Get("tree"); got != "jobs["+fields+",jobs["+fields+"]{0,501}]{0,501}" {
				t.Errorf("default nested tree selection = %q", got)
			}
			// Worker maps _class and lastBuild and retains known empty child arrays.
			_, _ = w.Write([]byte(`{"jobs":[{"name":"branch","_class":"com.cloudbees.hudson.plugins.folder.Folder","jobs":[]}]}`))
		case "/jenkins/job/redirect/api/json":
			w.Header().Set("Location", other.URL+"/elsewhere")
			w.WriteHeader(http.StatusFound)
		case "/jenkins/job/unauthorized/api/json":
			w.WriteHeader(http.StatusUnauthorized)
		case "/jenkins/job/bad-reply/api/json":
			_, _ = w.Write([]byte(`{"jobs":[{"name":{} }]}`))
		default:
			t.Errorf("unexpected Jenkins path %q", r.URL.EscapedPath())
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer origin.Close()
	seedJenkinsSavedController(t, f, id, "Fixture", origin.URL+"/jenkins/", &ref, 1)
	seedJenkinsSavedController(t, f, blockedID, "Private refused", origin.URL+"/jenkins/", &ref, 0)
	seedJenkinsSavedController(t, f, selfID, "Own daemon refused", f.options.apiOrigin, &ref, 1)
	seedJenkinsSavedController(t, f, missingTokenID, "Missing token", origin.URL+"/jenkins/", nil, 1)
	get := func(controllerID, params, authToken string) *httptest.ResponseRecorder {
		return call(t, f.app.handler, "GET", route+"/"+controllerID+"/jobs?"+params, "", authToken, nil)
	}
	const pageArgs = "offset=4&limit=1&depth=1"
	status(t, get(id, pageArgs, ""), http.StatusUnauthorized)
	status(t, get(id, pageArgs, denied), http.StatusForbidden)
	status(t, get(blockedID, pageArgs, viewToken), http.StatusBadRequest)
	status(t, get(selfID, pageArgs, viewToken), http.StatusBadRequest)
	status(t, get(missingTokenID, pageArgs, viewToken), http.StatusBadGateway)
	status(t, get(id, "depth=256", viewToken), http.StatusBadRequest)
	if originHits.Load() != 0 {
		t.Fatal("permission, address, or input refusal reached Jenkins")
	}
	const jobs = `[{"name":"deploy","full_name":"deploy","kind":"pipeline","class":"org.jenkinsci.plugins.workflow.job.WorkflowJob","color":"blue","last_build":{"number":42,"result":"SUCCESS","building":false,"timestamp":1765010000000,"duration_ms":1800}}]`
	page := get(id, pageArgs+"&paged=true", viewToken)
	status(t, page, http.StatusOK)
	requireJenkinsWire(t, page, `{"jobs":`+jobs+`,"has_more":true,"next_offset":5}`)
	legacy := get(id, pageArgs, viewToken)
	status(t, legacy, http.StatusOK)
	requireJenkinsWire(t, legacy, jobs)
	if legacy.Header().Get("X-Jenkins-Next-Offset") != "5" {
		t.Fatal("legacy continuation header changed")
	}
	folder := get(id, "folder=team%2Ffeature%252Fx&paged=true", viewToken)
	status(t, folder, http.StatusOK)
	requireJenkinsWire(t, folder, `{"jobs":[{"name":"branch","full_name":"team/feature%2Fx/branch","kind":"folder","class":"com.cloudbees.hudson.plugins.folder.Folder","children":[]}]}`)
	for _, name := range []string{"redirect", "unauthorized", "bad-reply"} {
		w := get(id, "folder="+name, viewToken)
		status(t, w, http.StatusBadGateway)
		var problem map[string]any
		if json.Unmarshal(w.Body.Bytes(), &problem) != nil || problem["code"] != "upstream" ||
			strings.Contains(w.Body.String(), token) || strings.Contains(w.Body.String(), ref) {
			t.Fatalf("%s returned an unexpected or sensitive problem: %s", name, w.Body.String())
		}
	}
	if n := originHits.Load(); n != 6 || otherHits.Load() != 0 {
		t.Fatalf("expected six admitted origin reads and zero redirect reads, got %d/%d", n, otherHits.Load())
	}
}
