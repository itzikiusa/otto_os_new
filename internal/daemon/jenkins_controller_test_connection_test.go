package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"

	"otto/internal/access"
	"otto/internal/secrets"
	"otto/internal/spa"
	"otto/internal/state"
)

func TestIntegratedJenkinsRegisteredControllerAutomaticConnectionTest(t *testing.T) {
	const workerSHA = "c8b75c117b6ed77b65451f05a9f95b193dd6fa248e9e2112613e5e1bae61ba9f"
	root := os.Getenv("OTTO_TEST_CI_ACTIVE_ROOT")
	if root == "" {
		t.Skip("set OTTO_TEST_CI_ACTIVE_ROOT to the pinned first-party CI fixture")
	}
	pkg, found := spa.NewFirstPartyPluginUI(root).ResolveActive("ci")
	if !found || pkg.Worker.SHA256 != workerSHA {
		t.Fatal("CI proof requires the exact rc.19 worker")
	}
	vault := secrets.NewFileStore(t.TempDir())
	f := integrated(t, func(_ *state.Store, options *BootOptions) {
		options.Secrets = vault
		options.Environment = append(options.Environment, "OTTO_FIRST_PARTY_PLUGIN_DIR="+root)
	})
	_, owner := seedAccount(t, f, "ci-probe-owner", true)
	viewer, view := seedAccount(t, f, "ci-probe-viewer", false)
	_, denied := seedAccount(t, f, "ci-probe-denied", false)
	if err := f.app.grants.SetGrants(context.Background(), viewer.ID, []access.Grant{{Feature: access.Ci, Capability: access.View}}); err != nil {
		t.Fatal(err)
	}

	const token = "ci-automatic-probe-good-synthetic-token"
	const badToken = "ci-automatic-probe-denied-synthetic-token"
	const job = "/jenkins/job/team/job/feature%252Fx/"
	const fields = "_class,name,color,lastBuild[number,result,building,timestamp,duration]"
	const tree = "jobs[" + fields + ",jobs[" + fields + "]{0,501}]{0,501}"
	type request struct{ path, tree string }
	type reply struct {
		status int
		body   string
	}
	expected := map[request]reply{
		{"/jenkins/api/json", "_class"}:                           {200, `{"_class":"hudson.model.Hudson"}`},
		{"/jenkins/me/api/json", "id,fullName"}:                   {200, `{"id":"probe-id","fullName":"Fixture user ` + token + `"}`},
		{"/jenkins/pluginManager/api/json", "plugins[shortName]"}: {403, ""},
		{"/jenkins/api/json", tree}:                               {200, `{"jobs":[{"name":"no-build","_class":"hudson.model.FreeStyleProject"},{"name":"team","_class":"com.cloudbees.hudson.plugins.folder.Folder","jobs":[{"name":"feature%2Fx","_class":"org.jenkinsci.plugins.workflow.job.WorkflowJob","lastBuild":{"number":42,"result":"SUCCESS"}}]}]}`},
		{job, ""}:                                                 {200, `<a href="build?delay=0sec">Build Now</a>`},
		{job + "42/replay/", ""}:                                  {200, `<form action="run"><textarea name="mainScript">never returned</textarea></form>`},
		{job + "42/stages/tree", ""}:                              {200, `{"data":{"stages":[]}}`},
		{job + "42/wfapi/describe", ""}:                           {404, ""},
	}
	var mu sync.Mutex
	observed := map[request]int{}
	refused := 0
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		username, password, ok := r.BasicAuth()
		key := request{r.URL.EscapedPath(), r.URL.Query().Get("tree")}
		response, known := expected[key]
		if !ok || username != "fixture-ci" || !known || r.Method != "GET" ||
			r.UserAgent() != "Otto-Jenkins/1.0" || r.Header.Get("Cookie") != "" || r.Header.Get("Jenkins-Crumb") != "" {
			t.Error("automatic connection probe used an unguarded or unexpected Jenkins request")
			w.WriteHeader(http.StatusNotImplemented)
			return
		}
		mu.Lock()
		if password == token {
			observed[key]++
		} else if password == badToken && key == (request{"/jenkins/api/json", "_class"}) {
			refused++
			response = reply{401, "refused " + badToken}
		} else {
			t.Error("unexpected Jenkins credential or a secondary probe after root auth failed")
			response = reply{501, ""}
		}
		mu.Unlock()
		w.Header().Set("X-Jenkins", "2.550")
		w.WriteHeader(response.status)
		_, _ = w.Write([]byte(response.body))
	}))
	defer origin.Close()

	register := func(secret string) string {
		t.Helper()
		body, err := json.Marshal(map[string]any{
			"name": "Jenkins fixture", "url": origin.URL + "/jenkins", "username": "fixture-ci",
			"token": secret, "allow_private": true,
		})
		if err != nil {
			t.Fatal(err)
		}
		rec := call(t, f.app.handler, http.MethodPost, jenkinsControllersRoute, string(body), owner, nil)
		status(t, rec, http.StatusCreated)
		id, ok := jsonBody(t, rec)["id"].(string)
		if !ok || id == "" {
			t.Fatal("new Jenkins controller did not return its ID")
		}
		return id
	}
	goodID, badID := register(token), register(badToken)
	connect := func(id, bearer string) *httptest.ResponseRecorder {
		return call(t, f.app.handler, http.MethodPost, jenkinsControllersRoute+"/"+id+"/test", "", bearer, nil)
	}
	status(t, connect(goodID, ""), http.StatusUnauthorized)
	status(t, connect(goodID, denied), http.StatusForbidden)
	status(t, connect("01M93TV93P8HM2QKG2Z3G8F0E0", owner), http.StatusNotFound)
	mu.Lock()
	unexpected := len(observed) != 0 || refused != 0
	mu.Unlock()
	if unexpected {
		t.Fatal("registration or denied connection test reached Jenkins")
	}

	good := connect(goodID, view)
	status(t, good, http.StatusOK)
	var result jenkinsConnectionTest
	if err := json.Unmarshal(good.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if !result.OK || result.Problem != "" || result.LatencyMS < 0 || result.Version != "2.550" ||
		result.User == nil || *result.User != (jenkinsTestUser{"probe-id", "Fixture user [redacted]"}) ||
		result.ProbeJob != "team/feature%2Fx" ||
		result.Permissions != (jenkinsTestPermissions{jenkinsYes, jenkinsYes, jenkinsYes, jenkinsNo}) ||
		result.Plugins != (jenkinsTestPlugins{jenkinsYes, jenkinsNo}) ||
		result.Message != "Connected to Jenkins 2.550 as probe-id. It may: read, build, replay." ||
		strings.Contains(good.Body.String(), token) || strings.Contains(good.Body.String(), "never returned") {
		t.Fatal("connection test did not retain the complete safe legacy proof shape")
	}

	bad := connect(badID, view)
	status(t, bad, http.StatusOK)
	result = jenkinsConnectionTest{}
	if err := json.Unmarshal(bad.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.OK || result.Problem != "auth" || result.User != nil || result.Version != "" ||
		result.Permissions != (jenkinsTestPermissions{jenkinsUnknown, jenkinsUnknown, jenkinsUnknown, jenkinsUnknown}) ||
		result.Plugins != (jenkinsTestPlugins{jenkinsUnknown, jenkinsUnknown}) || strings.Contains(bad.Body.String(), badToken) {
		t.Fatal("Jenkins auth failure was not returned as the safe in-band test result")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(observed) != len(expected) || refused != 1 {
		t.Fatalf("wanted the eight successful proof requests and one rejected root only, got %d/%d", len(observed), refused)
	}
	for key, got := range observed {
		if got != 1 {
			t.Fatalf("automatic test duplicated %v %d times", key, got)
		}
	}
}
