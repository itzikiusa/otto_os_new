package daemon

import (
	"context"
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"otto/internal/access"
	"otto/internal/secrets"
	"otto/internal/spa"
	"otto/internal/state"
)

func TestIntegratedJenkinsConsoleAndStageLogsInstalled(t *testing.T) {
	root, sha := os.Getenv("OTTO_TEST_CI_LOG_ACTIVE_ROOT"), os.Getenv("OTTO_TEST_CI_LOG_WORKER_SHA256")
	if root == "" && sha == "" {
		t.Skip("set the isolated active CI package root and exact upgraded worker SHA")
	}
	worker, ok := spa.NewFirstPartyPluginUI(root).ResolveActive("ci")
	if !ok || sha == "" || sha == "c8b75c117b6ed77b65451f05a9f95b193dd6fa248e9e2112613e5e1bae61ba9f" || worker.Worker.SHA256 != sha {
		t.Fatal("console proof requires the exact upgraded CI package")
	}
	const id = "01M93TV93P8HM2QKG2Z3G8F0C3"
	const blocked = "01M93TV93P8HM2QKG2Z3G8F0C4"
	const secret = "synthetic-console-token"
	const job = "job=team%2Ffeature%252Fx&number=42"
	const path = "/jenkins/job/team/job/feature%252Fx/42/"
	ref := "jenkins-" + id
	vault := &jenkinsStatusProbeSecrets{SecretStore: secrets.NewFileStore(t.TempDir()), ref: ref}
	if err := vault.Put(ref, secret); err != nil {
		t.Fatal(err)
	}
	f := integrated(t, func(_ *state.Store, options *BootOptions) {
		options.Secrets = vault
		options.Environment = append(options.Environment, "OTTO_FIRST_PARTY_PLUGIN_DIR="+root)
	})
	viewer, viewToken := seedAccount(t, f, "fixture-console-viewer", false)
	editor, editToken := seedAccount(t, f, "fixture-console-editor", false)
	_, denied := seedAccount(t, f, "fixture-console-ungranted", false)
	for _, item := range []struct {
		id  string
		cap access.Capability
	}{{viewer.ID, access.View}, {editor.ID, access.Edit}} {
		if err := f.app.grants.SetGrants(context.Background(), item.id, []access.Grant{{Feature: access.Ci, Capability: item.cap}}); err != nil {
			t.Fatal(err)
		}
	}

	var hits, heads, stageHits atomic.Int32
	var stageText atomic.Value
	stageText.Store("stage-one\r\n")
	basic := base64.StdEncoding.EncodeToString([]byte("fixture-ci:" + secret))
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		user, token, ok := r.BasicAuth()
		if !ok || user != "fixture-ci" || token != secret || r.UserAgent() != "Otto-Jenkins/1.0" ||
			r.Header.Get("Cookie") != "" || r.Header.Get("Jenkins-Crumb") != "" {
			t.Error("Jenkins log transport lost guarded saved authentication")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.EscapedPath() {
		case path + "logText/progressiveText":
			start := r.URL.Query().Get("start")
			if r.Method == http.MethodHead && start == "0" {
				heads.Add(1)
				w.Header().Set("X-Text-Size", strconv.Itoa(jenkinsConsoleFirstTail+16))
				return
			}
			if r.Method != http.MethodGet {
				t.Error("unexpected console method")
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			switch start {
			case "16":
				console := "partial\nline \x1b[8mha:ignored\x1b[0m" + secret + "\r\n" + basic + "\n"
				w.Header().Set("X-Text-Size", "128")
				w.Header().Set("X-More-Data", "true")
				_, _ = io.WriteString(w, console)
			case "128":
				_, _ = io.WriteString(w, "next\r\n")
			case "404":
				w.WriteHeader(http.StatusUnauthorized)
			default:
				t.Error("wrong raw console cursor")
				w.WriteHeader(http.StatusBadRequest)
			}
		case path + "stages/log":
			stageHits.Add(1)
			if r.Method != http.MethodGet || r.URL.RawQuery != "nodeId=stage%20id%2F1" {
				t.Error("wrong stage method or single escaped node selector")
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_, _ = io.WriteString(w, stageText.Load().(string))
		default:
			t.Error("unexpected console origin operation")
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer peer.Close()
	seedJenkinsSavedController(t, f, id, "Saved CI log fixture", peer.URL+"/jenkins/", &ref, 1)
	seedJenkinsSavedController(t, f, blocked, "Refused loopback", peer.URL+"/jenkins/", &ref, 0)
	request := func(method, controller, suffix, token string) *httptest.ResponseRecorder {
		return call(t, f.app.handler, method, jenkinsControllersRoute+"/"+controller+suffix, "", token, nil)
	}
	const console = "/log?" + job
	const stage = "/stage-log?" + job + "&node=stage+id%2F1"
	status(t, request("GET", id, console, ""), http.StatusUnauthorized)
	status(t, request("GET", id, stage, denied), http.StatusForbidden)
	status(t, request("HEAD", id, console, viewToken), http.StatusForbidden)
	status(t, request("HEAD", id, stage, viewToken), http.StatusForbidden)
	for _, tail := range []string{console, stage} {
		post := request("POST", id, tail, editToken)
		status(t, post, http.StatusMethodNotAllowed)
		if post.Header().Get("Allow") != "GET,HEAD" {
			t.Fatal("read-only Jenkins log method contract changed")
		}
	}
	status(t, request("GET", blocked, console, viewToken), http.StatusBadRequest)
	for _, item := range []struct{ suffix, reason string }{
		{"/log?job=team", "missing field `number`"},
		{console + "&number=3", "duplicate field `number`"},
		{console + "&start=", "start: cannot parse integer from empty string"},
		{console + "&start=18446744073709551616", "start: number too large to fit in target type"},
		{"/stage-log?" + job, "missing field `node`"},
		{"/log?job=team%2F..%2Ftarget&number=42", "invalid Jenkins job path"},
	} {
		reply := request("GET", id, item.suffix, viewToken)
		status(t, reply, http.StatusBadRequest)
		requireJenkinsWire(t, reply, "Failed to deserialize query string: "+item.reason)
	}
	if hits.Load() != 0 || vault.reads.Load() != 0 {
		t.Fatal("denied or invalid requests opened the origin or loaded the token")
	}

	first := request("GET", id, console, viewToken)
	status(t, first, http.StatusOK)
	requireJenkinsWire(t, first, `{"text":"line **********\n**********\n","next_offset":128,"more":true,"dropped_lines":0,"truncated":true}`)
	follow := request("GET", id, console+"&start=128", viewToken)
	status(t, follow, http.StatusOK)
	requireJenkinsWire(t, follow, `{"text":"next\n","next_offset":128,"more":false,"dropped_lines":0,"truncated":false}`)
	upstreamDenied := request("GET", id, console+"&start=404", viewToken)
	status(t, upstreamDenied, http.StatusBadGateway)
	if strings.Contains(upstreamDenied.Body.String(), secret) {
		t.Fatal("upstream refusal disclosed the saved token")
	}
	firstStage := request("GET", id, stage, viewToken)
	status(t, firstStage, http.StatusOK)
	requireJenkinsWire(t, firstStage, `{"text":"stage-one\n","dropped_lines":0,"next_offset":11}`)
	stageText.Store("stage-one\r\nstage-two\n")
	nextStage := request("GET", id, stage+"&start=11", viewToken)
	status(t, nextStage, http.StatusOK)
	requireJenkinsWire(t, nextStage, `{"text":"stage-two\n","dropped_lines":0,"next_offset":21,"incremental":true}`)
	stageText.Store("shrank\n")
	restart := request("GET", id, stage+"&start=21", viewToken)
	status(t, restart, http.StatusOK)
	requireJenkinsWire(t, restart, `{"text":"shrank\n","dropped_lines":0,"next_offset":7}`)
	head := request("HEAD", id, console+"&start=128", editToken)
	status(t, head, http.StatusOK)
	if head.Body.Len() != 0 || head.Header().Get("Content-Length") == "" {
		t.Fatal("authorized HEAD did not keep response headers while suppressing its body")
	}
	stageHead := request("HEAD", id, stage, editToken)
	status(t, stageHead, http.StatusOK)
	if stageHead.Body.Len() != 0 {
		t.Fatal("stage HEAD wrote a body")
	}
	if heads.Load() != 1 || stageHits.Load() != 5 || hits.Load() != 10 {
		t.Fatalf("unexpected exact origin counts: HEAD=%d stage=%d all=%d", heads.Load(), stageHits.Load(), hits.Load())
	}
}

func TestIntegratedJenkinsConsoleLogRC19DeclinesBeforeSecrets(t *testing.T) {
	root := os.Getenv("OTTO_TEST_CI_ACTIVE_ROOT")
	if root == "" {
		t.Skip("set the verified rc.19 CI activation root")
	}
	worker, ok := spa.NewFirstPartyPluginUI(root).ResolveActive("ci")
	if !ok || worker.Worker.SHA256 != "c8b75c117b6ed77b65451f05a9f95b193dd6fa248e9e2112613e5e1bae61ba9f" {
		t.Fatal("old-worker control requires exact rc.19")
	}
	const id = "01M93TV93P8HM2QKG2Z3G8F0C5"
	ref := "jenkins-" + id
	vault := &jenkinsStatusProbeSecrets{SecretStore: secrets.NewFileStore(t.TempDir()), ref: ref}
	if err := vault.Put(ref, "synthetic-legacy-token"); err != nil {
		t.Fatal(err)
	}
	f := integrated(t, func(_ *state.Store, options *BootOptions) {
		options.Secrets = vault
		options.Environment = append(options.Environment, "OTTO_FIRST_PARTY_PLUGIN_DIR="+root)
	})
	_, token := seedAccount(t, f, "fixture-console-legacy", true)
	var origin atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { origin.Add(1) }))
	defer peer.Close()
	seedJenkinsSavedController(t, f, id, "Old CI saved fixture", peer.URL+"/jenkins/", &ref, 1)
	base := jenkinsControllersRoute + "/" + id
	status(t, call(t, f.app.handler, "GET", base, "", token, nil), http.StatusOK)
	for _, tail := range []string{"/log?job=project&number=42", "/stage-log?job=project&number=42&node=stage-1"} {
		reply := call(t, f.app.handler, "GET", base+tail, "", token, nil)
		status(t, reply, http.StatusBadGateway)
		requireJenkinsWire(t, reply, `{"code":"upstream","message":"upstream: The installed CI worker lacks the Jenkins log operation."}`)
	}
	if origin.Load() != 0 || vault.reads.Load() != 0 {
		t.Fatal("unsupported worker reached an origin or loaded saved credentials")
	}
}

func TestJenkinsStageTailRetainsRawOffsetAtFollowBudget(t *testing.T) {
	prefix := strings.Repeat("x", jenkinsStageFollowLimit+8)
	body := prefix + strings.Repeat("line\n", jenkinsStageFollowLimit/5+2)
	tail, err := collectJenkinsStageTail(context.Background(), strings.NewReader(body), uint64(len(prefix)))
	if err != nil || !tail.truncated || !tail.incremental || tail.offset != uint64(len(prefix)+jenkinsStageFollowLimit) ||
		len(tail.body) > jenkinsStageTailKeep || !strings.Contains(string(tail.body), "line\n") {
		t.Fatalf("stage follow budget lost raw cursor: offset=%d visible=%d err=%v", tail.offset, len(tail.body), err)
	}
}
