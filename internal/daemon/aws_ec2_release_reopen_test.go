//go:build !otto_aws_console_plugin_only && darwin && arm64

package daemon

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"otto/internal/access"
	"otto/internal/aws"
	"otto/internal/core"
	"otto/internal/secrets"
	"otto/internal/spa"
	"otto/internal/state"
	"otto/internal/telemetry"
	"otto/internal/telemetryrequest"
)

const (
	awsReleaseRC19Worker      = "5cd2413212a71a1827f2b873155c396bf9b4341ee2241b73afd19f0fc1f05e24"
	awsReleaseRC19Marker      = "d18ded839afdee72f798257f25549fdb7bde75733538ed4edd0d734c0b8d87b1"
	awsReleaseRC19Manifest    = "ff88efed94ec1b0abe1b1a1deef5405e108ebdc48243d9d3da0cbea3113acad5"
	awsReleaseRC19UI          = "2fe40c517d6c6f2424d127e7630df9186523492c409315c53e7b66029db4f139"
	awsReleaseCandidate       = "62fc84e594fc0d81ba5ddfbf943b9f4c99fde176758f8fc15bf99bb51be30080"
	awsReleaseSyntheticKeyID  = "fixture-key-no-aws-authority"
	awsReleaseSyntheticSecret = "fixture-secret-for-loopback-signature-only"
)

type awsReleaseSpans struct{ entries []telemetry.SpanRecord }

func (*awsReleaseSpans) Enabled() bool                      { return true }
func (s *awsReleaseSpans) Record(span telemetry.SpanRecord) { s.entries = append(s.entries, span) }

func TestMountedAWSReleaseEC2ExactSelectionColdReopenAndRollback(t *testing.T) {
	if os.Getenv("OTTO_TEST_AWS_RELEASE_REPLAY") != "1" {
		t.Skip("explicit pinned AWS release fixture required")
	}
	ctx := context.Background()
	installed := t.TempDir()
	stock, candidate := awsReleaseStageSelection(t, installed)
	marker := filepath.Join(installed, "aws", "active.json")
	selectVersion := func(receipt []byte, expected string) {
		t.Helper()
		if err := os.WriteFile(marker+".next", receipt, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(marker+".next", marker); err != nil {
			t.Fatal(err)
		}
		selected, ok := spa.NewFirstPartyPluginUI(installed).ResolveActive("aws")
		if !ok || selected.Worker.SHA256 != expected || selected.UIManifestSHA256 != awsReleaseRC19UI {
			t.Fatal("selected AWS descriptor or bytes were not verified")
		}
	}
	home, profile := t.TempDir(), t.TempDir()
	t.Setenv("OTTO_AWS_BIN", filepath.Join(home, "never-execute-aws"))
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(home, "absent-config"))
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(home, "absent-credentials"))
	fixed := time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC)
	var peerMu sync.Mutex
	var peerTokens []string
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(io.LimitReader(r.Body, 4096))
		if err != nil {
			t.Error(err)
			w.WriteHeader(500)
			return
		}
		const first = "Action=DescribeInstances&Version=2016-11-15&MaxResults=1000&Filter.1.Name=instance-state-name&Filter.1.Value.1=running"
		const second = first + "&NextToken=resume%2Fwire"
		const content = "application/x-www-form-urlencoded; charset=utf-8"
		date := fixed.UTC().Format("20060102T150405Z")
		headers := [][2]string{{"host", aws.HostFor("ec2", "eu-west-1")}, {"content-type", content}, {"x-amz-date", date}}
		signed := aws.Authorization("POST", "/", headers, body, awsReleaseSyntheticKeyID, awsReleaseSyntheticSecret, "eu-west-1", "ec2", fixed)
		if r.Method != "POST" || r.URL.Path != "/" || r.URL.RawQuery != "" || r.Host != headers[0][1] ||
			r.Header.Get("Authorization") != signed || r.Header.Get("X-Amz-Date") != date || r.Header.Get("Content-Type") != content ||
			(string(body) != first && string(body) != second) {
			t.Error("the disposable peer received an unexpected request shape or signature")
			w.WriteHeader(500)
			return
		}
		id, token := "i-00000001", "first"
		continuation := "<nextToken>resume/wire</nextToken>"
		if string(body) == second {
			id, token, continuation = "i-00000002", "second", ""
		}
		peerMu.Lock()
		peerTokens = append(peerTokens, token)
		peerMu.Unlock()
		_, _ = fmt.Fprintf(w, `<DescribeInstancesResponse xmlns="urn:fixture"><reservationSet><item><instancesSet><item><instanceId>%s</instanceId><instanceState><name>running</name></instanceState><tagSet><item><key>Name</key><value>fixture-%s</value></item></tagSet></item></instancesSet></item></reservationSet>%s</DescribeInstancesResponse>`, id, token, continuation)
	}))
	defer peer.Close()
	seen := func() []string {
		peerMu.Lock()
		defer peerMu.Unlock()
		return append([]string{}, peerTokens...)
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	fileStore := secrets.NewFileStore(t.TempDir())
	db := filepath.Join(profile, "otto.db")
	openApp := func(selected bool) (*bootFixture, func()) {
		t.Helper()
		store, err := state.Open(ctx, db)
		if err != nil {
			t.Fatal(err)
		}
		opts := privateFixtureFacts(t)
		opts.Home = func() (string, bool) { return home, true }
		opts.Kubernetes = privateKubernetesAdapters(t, opts.Home)
		opts.Usage = privateUsageAdapters(opts.Home)
		opts.Secrets = fileStore
		opts.apiOrigin = "http://" + listener.Addr().String()
		opts.awsNative = aws.NewNativeClient(aws.NativeOptions{Mode: aws.NativeAWS, Endpoint: peer.URL, Now: func() time.Time { return fixed }})
		opts.Environment = append(opts.Environment, "OTTO_FIRST_PARTY_PLUGIN_DIR="+installed)
		if selected {
			opts.Environment = append(opts.Environment, awsEC2WorkerSwitch+"=1")
		}
		app, err := newApplication(ctx, store, opts)
		if err != nil {
			_ = store.Close()
			t.Fatal(err)
		}
		closed := false
		close := func() {
			if !closed {
				closed = true
				app.Close()
				if err := store.Close(); err != nil {
					t.Error(err)
				}
			}
		}
		t.Cleanup(close)
		return &bootFixture{app: app, store: store}, close
	}

	// Mount the real candidate descriptor while leaving the default switch unset.
	selectVersion(candidate, awsReleaseCandidate)
	prior, closePrior := openApp(false)
	owner, ownerToken := seedAccount(t, prior, "aws-release-owner", true)
	viewer, viewerToken := seedAccount(t, prior, "aws-release-view", false)
	outsider, outsiderToken := seedAccount(t, prior, "aws-release-other", false)
	for _, id := range []string{viewer.ID, outsider.ID} {
		if err := prior.app.grants.SetGrants(ctx, id, []access.Grant{
			{Feature: access.Aws, Capability: access.View}, {Feature: access.AwsEc2, Capability: access.View},
		}); err != nil {
			t.Fatal(err)
		}
	}
	account := call(t, prior.app.handler, http.MethodPost, "/api/v1/aws/accounts",
		`{"name":"AWS release fixture","auth_mode":"access_keys","access_key_id":"`+awsReleaseSyntheticKeyID+`","secret_access_key":"`+awsReleaseSyntheticSecret+`","region":"eu-west-1"}`, ownerToken, nil)
	status(t, account, http.StatusCreated)
	id := jsonBody(t, account)["id"].(string)
	repo := access.NewResourceAccessRepo(prior.store)
	policy, err := repo.GetPolicy(ctx, access.AWSAccount, id)
	if err != nil {
		t.Fatal(err)
	}
	policy.Mode = access.Enforced
	policy.Rules = append(policy.Rules, access.AccessRule{
		ID: core.NewID(), SubjectKind: access.SubjectUser, SubjectID: viewer.ID, Effect: access.Allow,
		Operations: []string{"discover", "ec2_view"}, GrantableOperations: []string{},
	})
	if _, err = repo.PutPolicy(ctx, policy, policy.Revision, access.AccessActor{RealUserID: owner.ID}); err != nil {
		t.Fatal(err)
	}
	stored, err := repo.GetPolicy(ctx, access.AWSAccount, id)
	if err != nil {
		t.Fatal(err)
	}
	path := "/api/v1/aws/accounts/" + id + "/ec2/instances?region=eu-west-1&state=running&q=fixture-"
	assertCycle := func(f *bootFixture, wanted, attribution string) string {
		t.Helper()
		sink := &awsReleaseSpans{}
		handler := telemetryrequest.Wrap(f.app.handler, func() telemetry.SpanSink { return sink })
		before := len(seen())
		status(t, call(t, handler, http.MethodGet, path, "", "", nil), http.StatusUnauthorized)
		status(t, call(t, handler, http.MethodGet, path, "", outsiderToken, nil), http.StatusNotFound)
		status(t, call(t, handler, http.MethodGet, strings.Replace(path, "state=running", "state=unknown-state", 1), "", viewerToken, nil), http.StatusBadRequest)
		if len(seen()) != before {
			t.Fatal("denied or invalid request contacted the provider")
		}
		for _, span := range sink.entries {
			if span.Name == "plugin.aws.ec2_describe_instances" {
				t.Fatal("denied or invalid request started selected worker")
			}
		}
		sink.entries = nil
		w := call(t, handler, http.MethodGet, path, "", viewerToken, nil)
		status(t, w, http.StatusOK)
		body := w.Body.String()
		if !strings.Contains(body, "i-00000001") || !strings.Contains(body, "i-00000002") ||
			(wanted != "" && body != wanted) {
			t.Fatal("stock, selected or rollback JSON diverged", body)
		}
		if after := seen(); !reflect.DeepEqual(after[before:], []string{"first", "second"}) {
			t.Fatal("wrong provider pagination or duplicate request", after)
		}
		outcomes := []string{}
		var routeSpan telemetry.SpanRecord
		for _, span := range sink.entries {
			if span.Attributes["http.route"] == "/api/v1/aws/accounts/{id}/ec2/instances" {
				routeSpan = span
			}
		}
		for _, span := range sink.entries {
			if span.Name == "plugin.aws.ec2_describe_instances" {
				outcomes = append(outcomes, span.Status)
				if routeSpan.SpanID == "" || span.TraceID != routeSpan.TraceID || span.ParentSpanID == nil || *span.ParentSpanID != routeSpan.SpanID {
					t.Fatal("selected-worker outcome missing ordinary HTTP ancestry")
				}
			}
		}
		if (attribution == "" && len(outcomes) != 0) ||
			(attribution != "" && !reflect.DeepEqual(outcomes, []string{attribution})) {
			t.Fatal("incorrect selected AWS worker disposition", attribution, outcomes)
		}
		serialized, err := json.Marshal(sink.entries)
		if err != nil || bytes.Contains(serialized, []byte(awsReleaseSyntheticKeyID)) || bytes.Contains(serialized, []byte(awsReleaseSyntheticSecret)) ||
			strings.Contains(body, awsReleaseSyntheticKeyID) || strings.Contains(body, awsReleaseSyntheticSecret) {
			t.Fatal("synthetic credential marker crossed into response or span")
		}
		persistedPolicy, err := access.NewResourceAccessRepo(f.store).GetPolicy(ctx, access.AWSAccount, id)
		if err != nil || !reflect.DeepEqual(persistedPolicy, stored) {
			t.Fatal("resource policy changed on reopened profile", err)
		}
		row, err := aws.NewAccountRepo(f.store).Get(ctx, id)
		if err != nil || row.CreatedBy == nil || *row.CreatedBy != owner.ID || row.SecretRef == nil || *row.SecretRef != "aws-"+id {
			t.Fatal("account ownership or secret reference changed on reopened profile", err)
		}
		return body
	}
	baseline := assertCycle(prior, "", "")
	closePrior()
	current, closeCurrent := openApp(true)
	assertCycle(current, baseline, "ok")
	closeCurrent()
	selectVersion(stock, awsReleaseRC19Worker)
	rolledBack, closeRollback := openApp(true)
	assertCycle(rolledBack, baseline, "error")
	closeRollback()
}

func awsReleaseStageSelection(t *testing.T, target string) ([]byte, []byte) {
	t.Helper()
	original := os.Getenv("OTTO_TEST_AWS_RELEASE_RC19_ROOT")
	candidate := os.Getenv("OTTO_TEST_AWS_RELEASE_WORKER")
	if original == "" || candidate == "" {
		t.Fatal("pinned AWS release fixture paths missing")
	}
	digest := func(b []byte) string { sum := sha256.Sum256(b); return hex.EncodeToString(sum[:]) }
	read := func(path, want string) []byte {
		t.Helper()
		st, err := os.Lstat(path)
		if err != nil || !st.Mode().IsRegular() {
			t.Fatal("pinned AWS input is not a regular file", path, err)
		}
		b, err := os.ReadFile(path)
		if err != nil || digest(b) != want {
			t.Fatal("pinned AWS bytes changed", path, err)
		}
		return b
	}
	const srcVersion = "v0.9.5-rc.19"
	const nextVersion = "v0.9.5-rc.20+source.62fc84e594fc"
	const asset = "otto-plugin-aws-darwin-arm64"
	src := filepath.Join(original, "versions", srcVersion)
	old := read(filepath.Join(original, "active.json"), awsReleaseRC19Marker)
	descriptorBytes := read(filepath.Join(src, "otto-plugin.json"), awsReleaseRC19Manifest)
	read(filepath.Join(src, asset), awsReleaseRC19Worker)
	read(filepath.Join(src, "ui", "manifest.json"), awsReleaseRC19UI)
	blob := read(candidate, awsReleaseCandidate)
	oldDest := filepath.Join(target, "aws", "versions", srcVersion)
	newDest := filepath.Join(target, "aws", "versions", nextVersion)
	if err := os.CopyFS(oldDest, os.DirFS(src)); err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS(filepath.Join(newDest, "ui"), os.DirFS(filepath.Join(src, "ui"))); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(newDest, asset), blob, 0700); err != nil {
		t.Fatal(err)
	}
	var descriptor map[string]any
	if err := json.Unmarshal(descriptorBytes, &descriptor); err != nil {
		t.Fatal(err)
	}
	descriptor["version"] = nextVersion
	descriptor["executable"] = map[string]string{"file": asset, "sha256": awsReleaseCandidate}
	newManifest, err := json.Marshal(descriptor)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(newDest, "otto-plugin.json"), newManifest, 0600); err != nil {
		t.Fatal(err)
	}
	newMarker, err := json.Marshal(map[string]any{
		"version": nextVersion, "asset": asset, "sha256": awsReleaseCandidate,
		"package": map[string]any{
			"manifest": "otto-plugin.json", "sha256": digest(newManifest),
			"archive_sha256": digest(append(append([]byte{}, newManifest...), blob...)),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return old, newMarker
}
