//go:build !otto_aws_console_plugin_only && (darwin || linux)

package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	"otto/internal/access"
	"otto/internal/aws"
	"otto/internal/secrets"
	"otto/internal/spa"
	"otto/internal/state"
)

const awsEC2FixturePage = `<DescribeInstancesResponse xmlns="urn:ec2"><reservationSet><item><instancesSet><item><instanceId>i-00000001</instanceId><instanceState><name>running</name></instanceState><tagSet><item><key>Name</key><value>fixture-stock</value></item></tagSet></item></instancesSet></item></reservationSet></DescribeInstancesResponse>`

func TestMountedAWSInstalledEC2ReadSelectedDenialAndRollback(t *testing.T) {
	const projected = `#!/bin/sh
IFS= read -r command || exit 1
case "$command" in
  *'"operation":"ec2_describe_instances"'*) ;;
  *) exit 2 ;;
esac
printf '%s\n' '{"version":1,"kind":"fetch","page":0}'
IFS= read -r page || exit 3
case "$page" in
  *'"kind":"page"'*'i-00000001'*) ;;
  *) exit 4 ;;
esac
printf '%s\n' '{"version":1,"kind":"result","instances":[{"instance_id":"i-00000001","name":"fixture-worker","state":"running","tags":{"Name":"fixture-worker"}}]}'
`
	const legacy = `#!/bin/sh
IFS= read -r command || exit 1
printf '%s\n' '{"version":1,"output":{"profiles":[]}}'
`
	root := t.TempDir()
	old := awsEC2FixtureSelector(t, root, "v0.0.1", []byte(legacy))
	workerStarts := filepath.Join(root, "selected-starts")
	journal := "printf '%s\\n' started >> '" + strings.ReplaceAll(workerStarts, "'", "'\\''") + "'\n"
	current := awsEC2FixtureSelector(t, root, "v0.0.2",
		[]byte(strings.Replace(projected, "#!/bin/sh\n", "#!/bin/sh\n"+journal, 1)))
	marker := filepath.Join(root, "aws", "active.json")
	if err := os.WriteFile(marker, current, 0600); err != nil {
		t.Fatal(err)
	}
	f, path, owner, deny, count := mountAWSInstalledEC2Fixture(t, root, true)
	status(t, call(t, f.app.handler, http.MethodGet, path, "", "", nil), http.StatusUnauthorized)
	status(t, call(t, f.app.handler, http.MethodGet, path, "", deny, nil), http.StatusNotFound)
	if count.Load() != 0 {
		t.Fatal("AWS provider was contacted before authorization")
	}
	if _, err := os.Stat(workerStarts); !os.IsNotExist(err) {
		t.Fatal("denied request reached installed worker startup", err)
	}
	w := call(t, f.app.handler, http.MethodGet, path, "", owner, nil)
	status(t, w, http.StatusOK)
	if !strings.Contains(w.Body.String(), "fixture-worker") || count.Load() != 1 {
		t.Fatal("ordinary list did not accept worker output from one provider page", w.Body.String(), count.Load())
	}
	if err := os.WriteFile(marker+".rollback", old, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(marker+".rollback", marker); err != nil {
		t.Fatal(err)
	}
	w = call(t, f.app.handler, http.MethodGet, path, "", owner, nil)
	status(t, w, http.StatusOK)
	if !strings.Contains(w.Body.String(), "fixture-stock") || count.Load() != 2 {
		t.Fatal("rollback did not return stock bytes from the same saved account", w.Body.String(), count.Load())
	}
}

func TestMountedAWSInstalledEC2ReadDefaultOff(t *testing.T) {
	root := t.TempDir()
	workerStarts := filepath.Join(root, "default-starts")
	script := "#!/bin/sh\nprintf '%s\\n' started >> '" + strings.ReplaceAll(workerStarts, "'", "'\\''") + "'\nexit 27\n"
	selector := awsEC2FixtureSelector(t, root, "v0.0.1", []byte(script))
	if err := os.WriteFile(filepath.Join(root, "aws", "active.json"), selector, 0600); err != nil {
		t.Fatal(err)
	}
	f, path, owner, _, count := mountAWSInstalledEC2Fixture(t, root, false)
	w := call(t, f.app.handler, http.MethodGet, path, "", owner, nil)
	status(t, w, http.StatusOK)
	if !strings.Contains(w.Body.String(), "fixture-stock") || count.Load() != 1 {
		t.Fatal(w.Body.String(), count.Load())
	}
	if _, err := os.Stat(workerStarts); !os.IsNotExist(err) {
		t.Fatal("unset switch started installed worker", err)
	}
}

func TestMountedAWSInstalledEC2ReadExactCandidateAndRC19(t *testing.T) {
	const rc19SHA = "5cd2413212a71a1827f2b873155c396bf9b4341ee2241b73afd19f0fc1f05e24"
	candidatePath, candidateSHA := os.Getenv("OTTO_TEST_AWS_EC2_BIN"), os.Getenv("OTTO_TEST_AWS_EC2_SHA256")
	legacyPath := os.Getenv("OTTO_TEST_AWS_EC2_RC19_BIN")
	if candidatePath == "" || legacyPath == "" || candidateSHA == "" {
		t.Skip("set exact EC2 worker and RC19 fixture paths and candidate SHA")
	}
	pinned := func(path, digest string) []byte {
		t.Helper()
		data, err := os.ReadFile(path)
		sum := sha256.Sum256(data)
		if err != nil || hex.EncodeToString(sum[:]) != digest {
			t.Fatal("fixture executable does not match required digest", err)
		}
		return data
	}
	root := t.TempDir()
	old := awsEC2FixtureSelector(t, root, "v0.0.1", pinned(legacyPath, rc19SHA))
	candidate := awsEC2FixtureSelector(t, root, "v0.0.2", pinned(candidatePath, candidateSHA))
	marker := filepath.Join(root, "aws", "active.json")
	f, path, owner, _, count := mountAWSInstalledEC2Fixture(t, root, true)
	var stock string
	for index, receipt := range [][]byte{old, candidate, old} {
		if err := os.WriteFile(marker+".next", receipt, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(marker+".next", marker); err != nil {
			t.Fatal(err)
		}
		w := call(t, f.app.handler, http.MethodGet, path, "", owner, nil)
		status(t, w, http.StatusOK)
		if index == 0 {
			stock = w.Body.String()
		} else if w.Body.String() != stock {
			t.Fatal("candidate or rollback changed stock response bytes", w.Body.String())
		}
		if count.Load() != int32(index+1) {
			t.Fatal("fixture request replayed or skipped", count.Load())
		}
	}
	// A stock-equal mounted result alone cannot prove acceptance. Exercise the
	// same exact installed identity with the real worker adapter directly.
	project := selectedAWSEC2Projector(spa.NewFirstPartyPluginUI(root), t.TempDir())
	if err := os.WriteFile(marker, candidate, 0600); err != nil {
		t.Fatal(err)
	}
	pages := 0
	rows, ok := project(context.Background(), func() (string, bool, bool) {
		pages++
		return awsEC2FixturePage, false, pages == 1
	})
	if !ok || pages != 1 || len(rows) != 1 || rows[0].InstanceID != "i-00000001" {
		t.Fatal("exact selected binary did not emit an accepted EC2 result", pages, rows)
	}
}

func mountAWSInstalledEC2Fixture(t *testing.T, root string, selected bool) (*bootFixture, string, string, string, *atomic.Int32) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("OTTO_AWS_BIN", filepath.Join(home, "unavailable-fixture-cli"))
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(home, "empty-config"))
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(home, "empty-credentials"))
	count := new(atomic.Int32)
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count.Add(1)
		if err := r.ParseForm(); err != nil ||
			r.PostForm.Get("Action") != "DescribeInstances" ||
			r.PostForm.Get("Filter.1.Value.1") != "running" || r.Header.Get("Authorization") == "" {
			t.Error("unexpected unsigned or unscoped query", err)
		}
		_, _ = io.WriteString(w, awsEC2FixturePage)
	}))
	t.Cleanup(peer.Close)
	f := integrated(t, func(_ *state.Store, o *BootOptions) {
		o.Home = func() (string, bool) { return home, true }
		o.Secrets = secrets.NewFileStore(t.TempDir())
		o.awsNative = aws.NewNativeClient(aws.NativeOptions{Mode: aws.NativeAWS, Endpoint: peer.URL})
		o.Environment = append(o.Environment, "OTTO_FIRST_PARTY_PLUGIN_DIR="+root)
		if selected {
			o.Environment = append(o.Environment, awsEC2WorkerSwitch+"=1")
		}
	})
	_, owner := seedAccount(t, f, "aws-ec2-fixture-owner", true)
	outsider, deny := seedAccount(t, f, "aws-ec2-fixture-denied", false)
	if err := f.app.grants.SetGrants(context.Background(), outsider.ID, []access.Grant{
		{Feature: access.Aws, Capability: access.View}, {Feature: access.AwsEc2, Capability: access.View},
	}); err != nil {
		t.Fatal(err)
	}
	response := call(t, f.app.handler, http.MethodPost, "/api/v1/aws/accounts",
		`{"name":"Synthetic saved EC2 account","auth_mode":"access_keys","access_key_id":"fixture","secret_access_key":"synthetic-only","region":"eu-west-1"}`, owner, nil)
	status(t, response, http.StatusCreated)
	id := jsonBody(t, response)["id"].(string)
	return f, "/api/v1/aws/accounts/" + id + "/ec2/instances?region=eu-west-1&state=running", owner, deny, count
}

func awsEC2FixtureSelector(t *testing.T, root, version string, program []byte) []byte {
	t.Helper()
	asset := "otto-plugin-aws-" + runtime.GOOS + "-" + runtime.GOARCH
	versionDir := filepath.Join(root, "aws", "versions", version)
	if err := os.MkdirAll(filepath.Join(versionDir, "ui"), 0700); err != nil {
		t.Fatal(err)
	}
	write := func(rel string, bytes []byte, mode os.FileMode) string {
		t.Helper()
		if err := os.WriteFile(filepath.Join(versionDir, rel), bytes, mode); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(bytes)
		return hex.EncodeToString(sum[:])
	}
	uiAsset := write("ui/entry.mjs", []byte("export {};\n"), 0600)
	uiManifest := write("ui/manifest.json", []byte(`{"schema":1,"plugin":"aws","routes":[],"assets":{"entry.mjs":"`+uiAsset+`"}}`), 0600)
	executable := write(asset, program, 0700)
	manifest, err := json.Marshal(map[string]any{
		"schema": 1, "plugin": "aws", "version": version, "os": runtime.GOOS, "arch": runtime.GOARCH,
		"worker_protocol": 1, "host_abi": 1, "tools": []string{"aws_list_accounts"},
		"executable": map[string]string{"file": asset, "sha256": executable},
		"ui":         map[string]string{"manifest": "ui/manifest.json", "sha256": uiManifest},
	})
	if err != nil {
		t.Fatal(err)
	}
	descriptor := write("otto-plugin.json", manifest, 0600)
	marker, err := json.Marshal(map[string]any{
		"version": version, "asset": asset, "sha256": executable,
		"package": map[string]string{"manifest": "otto-plugin.json", "sha256": descriptor, "archive_sha256": executable},
	})
	if err != nil {
		t.Fatal(err)
	}
	return marker
}
