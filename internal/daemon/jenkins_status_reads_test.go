package daemon

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"otto/internal/access"
	"otto/internal/secrets"
	"otto/internal/spa"
	"otto/internal/state"
)

type jenkinsStatusProbeSecrets struct {
	secrets.SecretStore
	ref   string
	reads atomic.Int32
}

func (s *jenkinsStatusProbeSecrets) Get(ref string) (string, bool, error) {
	if ref == s.ref {
		s.reads.Add(1)
	}
	return s.SecretStore.Get(ref)
}

func TestIntegratedJenkinsUnavailableStatusAndQueueRefuseBeforeSecretLookup(t *testing.T) {
	const id = "01M93TV93P8HM2QKG2Z3G8F0B1"
	ref := "jenkins-" + id
	vault := &jenkinsStatusProbeSecrets{SecretStore: secrets.NewFileStore(t.TempDir()), ref: ref}
	if err := vault.Put(ref, "fixture-unavailable-jenkins-token"); err != nil {
		t.Fatal(err)
	}
	emptyPlugins := t.TempDir()
	f := integrated(t, func(_ *state.Store, options *BootOptions) {
		options.Secrets = vault
		options.Environment = append(options.Environment, "OTTO_FIRST_PARTY_PLUGIN_DIR="+emptyPlugins)
	})
	_, root := seedAccount(t, f, "fixture-ci-disabled-owner", true)
	var originHits atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { originHits.Add(1) }))
	defer peer.Close()
	seedJenkinsSavedController(t, f, id, "CI worker absent", peer.URL+"/jenkins/", &ref, 1)
	for _, suffix := range []string{"/status?summary=true", "/status", "/queue/5"} {
		w := call(t, f.app.handler, "GET", jenkinsControllersRoute+"/"+id+suffix, "", root, nil)
		status(t, w, http.StatusBadGateway)
		requireJenkinsWire(t, w, `{"code":"upstream","message":"upstream: The installed CI worker is unavailable."}`)
	}
	if originHits.Load() != 0 || vault.reads.Load() != 0 {
		t.Fatal("an unavailable CI package touched Jenkins or resolved its token")
	}
}

func TestIntegratedJenkinsSavedStatusAndQueueUsesInstalledWorker(t *testing.T) {
	root := os.Getenv("OTTO_TEST_CI_ACTIVE_ROOT")
	if root == "" {
		t.Skip("set OTTO_TEST_CI_ACTIVE_ROOT to the pinned first-party CI fixture")
	}
	packageUI, ok := spa.NewFirstPartyPluginUI(root).ResolveActive("ci")
	if !ok || packageUI.Worker.SHA256 != "c8b75c117b6ed77b65451f05a9f95b193dd6fa248e9e2112613e5e1bae61ba9f" {
		t.Fatal("CI proof requires the exact verified rc.19 worker")
	}

	const id = "01M93TV93P8HM2QKG2Z3G8F0B2"
	const blockedID = "01M93TV93P8HM2QKG2Z3G8F0B3"
	const activeSecret = "fixture-status-token-e136f3"
	ref := "jenkins-" + id
	vault := &jenkinsStatusProbeSecrets{SecretStore: secrets.NewFileStore(t.TempDir()), ref: ref}
	if err := vault.Put(ref, activeSecret); err != nil {
		t.Fatal(err)
	}
	f := integrated(t, func(_ *state.Store, options *BootOptions) {
		options.Secrets = vault
		options.Environment = append(options.Environment, "OTTO_FIRST_PARTY_PLUGIN_DIR="+root)
	})
	viewer, view := seedAccount(t, f, "fixture-ci-status-reader", false)
	_, denied := seedAccount(t, f, "fixture-ci-status-denied", false)
	if err := f.app.grants.SetGrants(context.Background(), viewer.ID,
		[]access.Grant{{Feature: access.Ci, Capability: access.View}}); err != nil {
		t.Fatal(err)
	}

	var originHits, summaries atomic.Int32
	summaryPair := make(chan struct{})
	joinSummary := func(r *http.Request) {
		if summaries.Add(1) == 2 {
			close(summaryPair)
		}
		select {
		case <-summaryPair:
		case <-r.Context().Done():
			t.Error("summary request canceled before both origin reads were dispatched")
		case <-time.After(2 * time.Second):
			t.Error("summary queue and computer reads did not overlap")
		}
	}
	const queueDoc = `{"items":[{"id":11,"task":{"name":"prepare"}},{"id":13,"task":{"name":"deploy"},"why":"Waiting for an executor","blocked":true,"inQueueSince":100},{"id":14,"task":{"name":"cleanup"},"stuck":true}]}`
	const agentsDoc = `{"busyExecutors":1,"totalExecutors":6,"computer":[{"displayName":"build-a","offline":false,"numExecutors":2,"idle":true,"assignedLabels":[{"name":"linux"}]},{"displayName":"build-b","offline":true,"temporarilyOffline":true,"offlineCauseReason":"Maintenance","numExecutors":4,"assignedLabels":[{"name":"mac"}]}]}`
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		originHits.Add(1)
		user, token, ok := r.BasicAuth()
		if !ok || user != "fixture-ci" || token != activeSecret || r.Method != "GET" ||
			r.Header.Get("Cookie") != "" || r.Header.Get("Jenkins-Crumb") != "" || r.UserAgent() != "Otto-Jenkins/1.0" {
			t.Error("status and queue reads must use only host-owned Jenkins authentication")
		}
		tree := r.URL.Query().Get("tree")
		switch r.URL.Path {
		case "/jenkins/queue/api/json":
			switch tree {
			case "items[id]":
				joinSummary(r)
				_, _ = io.WriteString(w, `{"items":[{"id":11},{"id":13},{"id":14}]}`)
			case "items[id,why,blocked,stuck,inQueueSince,task[name]]":
				_, _ = io.WriteString(w, queueDoc)
			default:
				t.Errorf("wrong queue tree %q", tree)
				w.WriteHeader(http.StatusBadRequest)
			}
		case "/jenkins/computer/api/json":
			switch tree {
			case "busyExecutors,totalExecutors,computer[offline]":
				joinSummary(r)
				_, _ = io.WriteString(w, `{"busyExecutors":1,"totalExecutors":6,"computer":[{"offline":false},{"offline":true}]}`)
			case "busyExecutors,totalExecutors,computer[displayName,offline,temporarilyOffline,offlineCauseReason,numExecutors,idle,assignedLabels[name]]":
				_, _ = io.WriteString(w, agentsDoc)
			default:
				t.Errorf("wrong agent tree %q", tree)
				w.WriteHeader(http.StatusBadRequest)
			}
		case "/jenkins/queue/item/5/api/json", "/jenkins/queue/item/99/api/json":
			if tree != "id,why,blocked,stuck,inQueueSince,cancelled,task[name],executable[number]" {
				t.Errorf("wrong queue-item tree %q", tree)
			}
			if r.URL.Path == "/jenkins/queue/item/99/api/json" {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			_, _ = io.WriteString(w, `{"id":5,"task":{"name":"release"},"inQueueSince":55,"cancelled":false,"executable":{"number":42}}`)
		default:
			t.Errorf("unexpected Jenkins read %q", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer peer.Close()

	seedJenkinsSavedController(t, f, id, "Saved CI status", peer.URL+"/jenkins/", &ref, 1)
	seedJenkinsSavedController(t, f, blockedID, "Private route refused", peer.URL+"/jenkins/", &ref, 0)
	get := func(controller, suffix, token string) *httptest.ResponseRecorder {
		return call(t, f.app.handler, "GET", jenkinsControllersRoute+"/"+controller+suffix, "", token, nil)
	}
	for _, suffix := range []string{"/status?summary=true", "/status?queue_limit=1", "/queue/5"} {
		status(t, get(id, suffix, ""), http.StatusUnauthorized)
		status(t, get(id, suffix, denied), http.StatusForbidden)
		status(t, get(blockedID, suffix, view), http.StatusBadRequest)
	}
	status(t, get(id, "/status?agent_limit=1&agent_limit=2", view), http.StatusBadRequest)
	status(t, get(id, "/status?summary=1", view), http.StatusBadRequest)
	status(t, get(id, "/queue/not-a-number", view), http.StatusBadRequest)
	status(t, get("missing", "/queue/5", view), http.StatusNotFound)
	if originHits.Load() != 0 || vault.reads.Load() != 0 {
		t.Fatal("auth, host admission or malformed input reached Jenkins or the secret store")
	}

	summary := get(id, "/status?summary=true", view)
	status(t, summary, http.StatusOK)
	requireJenkinsWire(t, summary, `{"queue":[],"agents":{"busy_executors":1,"total_executors":6,"agents":[]},"summary_only":true,"queue_count":3,"agents_online":1,"agents_total":2}`)
	details := get(id, "/status?queue_offset=1&queue_limit=0&agent_offset=1&agent_limit=1", view)
	status(t, details, http.StatusOK)
	const secondQueue = `{"id":13,"task":"deploy","why":"Waiting for an executor","blocked":true,"stuck":false,"in_queue_since":100}`
	const secondAgent = `{"name":"build-b","offline":true,"temporarily_offline":true,"offline_reason":"Maintenance","executors":4,"idle":false,"labels":["mac"]}`
	requireJenkinsWire(t, details, `{"queue":[`+secondQueue+`],"agents":{"busy_executors":1,"total_executors":6,"agents":[`+secondAgent+`]},"queue_count":3,"agents_online":1,"agents_total":2,"queue_has_more":true,"agents_has_more":false}`)
	full := get(id, "/status?queue_offset=9&agent_offset=9", view)
	status(t, full, http.StatusOK)
	const firstQueue = `{"id":11,"task":"prepare","blocked":false,"stuck":false,"in_queue_since":0}`
	const thirdQueue = `{"id":14,"task":"cleanup","blocked":false,"stuck":true,"in_queue_since":0}`
	const firstAgent = `{"name":"build-a","offline":false,"temporarily_offline":false,"executors":2,"idle":true,"labels":["linux"]}`
	requireJenkinsWire(t, full, `{"queue":[`+firstQueue+`,`+secondQueue+`,`+thirdQueue+`],"agents":{"busy_executors":1,"total_executors":6,"agents":[`+firstAgent+`,`+secondAgent+`]},"queue_count":3,"agents_online":1,"agents_total":2}`)
	queueItem := get(id, "/queue/5", view)
	status(t, queueItem, http.StatusOK)
	requireJenkinsWire(t, queueItem, `{"id":5,"task":"release","blocked":false,"stuck":false,"in_queue_since":55,"cancelled":false,"build_number":42}`)
	status(t, get(id, "/queue/99", view), http.StatusNotFound)
	if calls, resolutions := originHits.Load(), vault.reads.Load(); calls != 8 || resolutions != 5 {
		t.Fatalf("wanted 8 origin reads and exactly one saved-secret lookup per authorized operation, got %d/%d", calls, resolutions)
	}
}
