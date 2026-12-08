package k8s

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"otto/internal/chronotime"
	"otto/internal/core"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

func TestClusterNormalizationDiscoveryAndCapabilitiesSourceCases(t *testing.T) {
	if got := NormaliseNamespaces([]string{" Shop ", "shop", "PAYMENTS", " ", "Ö"}); !reflect.DeepEqual(got, []string{"payments", "shop", "Ö"}) {
		t.Fatal(got)
	}
	if got := CleanNamespace(ptr(" Mscasino ")); got == nil || *got != "mscasino" {
		t.Fatal(got)
	}
	if CleanNamespace(ptr(" ")) != nil || CleanNamespace(nil) != nil {
		t.Fatal("blank namespace")
	}
	contexts := ParseConfigView(fixtureJSON(t, "config_view"), "/private/config")
	if len(contexts) != 2 || contexts[0].Name != "prod" || contexts[0].Cluster != "prod-eks" || contexts[0].User != "prod-user" || contexts[0].Namespace == nil || *contexts[0].Namespace != "shop" || contexts[0].Current || contexts[0].Server == nil || *contexts[0].Server != "https://ABC.gr7.eu-west-1.eks.amazonaws.com" || !contexts[1].Current || contexts[1].Namespace != nil {
		t.Fatal(contexts)
	}
	raw, _ := json.Marshal(contexts)
	for _, secret := range []string{"REDACTED", "DATA+OMITTED", "exec"} {
		if strings.Contains(string(raw), secret) {
			t.Fatal(string(raw))
		}
	}
	if len(ParseConfigView(map[string]any{}, "x")) != 0 {
		t.Fatal("empty view")
	}
	for _, tc := range []struct {
		raw  string
		r, a bool
	}{{"", false, false}, {"analysisruns.argoproj.io\nrollouts.argoproj.io\n", true, false}, {"applications.argoproj.io\napplicationsets.argoproj.io\nrollouts.argoproj.io", true, true}} {
		r, a := ParseArgoResources(tc.raw)
		if r != tc.r || a != tc.a {
			t.Fatal(tc, r, a)
		}
	}
}
func TestClusterKubeconfigPathsAreRegularBoundedAndSourceOutsideAccess(t *testing.T) {
	root := t.TempDir()
	data := filepath.Join(root, "otto-data")
	if e := os.MkdirAll(filepath.Join(data, "kube"), 0700); e != nil {
		t.Fatal(e)
	}
	elsewhere := filepath.Join(root, "work", "prod.yaml")
	if e := os.MkdirAll(filepath.Dir(elsewhere), 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(elsewhere, []byte("apiVersion: v1\n"), 0600); e != nil {
		t.Fatal(e)
	}
	lookup := func(k string) (string, bool) {
		if k == "HOME" {
			return root, true
		}
		return "", false
	}
	got, e := ValidatedKubeconfigPath(" "+elsewhere+" ", data, lookup)
	if e != nil || got != elsewhere {
		t.Fatal(got, e)
	}
	big := filepath.Join(root, "big.yaml")
	f, e := os.Create(big)
	if e != nil {
		t.Fatal(e)
	}
	if e = f.Truncate(KubeconfigMaxBytes + 1); e != nil {
		t.Fatal(e)
	}
	f.Close()
	fifo := filepath.Join(root, "pipe")
	if e = syscall.Mkfifo(fifo, 0600); e != nil {
		t.Fatal(e)
	}
	for _, bad := range []string{filepath.Join(root, "missing"), root, big, fifo} {
		if _, e = ValidatedKubeconfigPath(bad, data, lookup); e == nil {
			t.Fatal(bad)
		}
	}
	inner := filepath.Join(data, "kube", "imported.yaml")
	if e = os.WriteFile(inner, []byte("apiVersion: v1\n"), 0600); e != nil {
		t.Fatal(e)
	}
	link := filepath.Join(root, "work", "link.yaml")
	if e = os.Symlink(inner, link); e != nil {
		t.Fatal(e)
	}
	for _, bad := range []string{inner, link} {
		if _, e = ValidatedKubeconfigPath(bad, data, lookup); e == nil {
			t.Fatal(bad)
		}
	}
	if _, e = readableKubeconfig(inner); e != nil {
		t.Fatal(e)
	}
	if got := ExpandKubeconfigTilde("~/.kube/config", lookup); got != root+"/.kube/config" {
		t.Fatal(got)
	}
	if got := ExpandKubeconfigTilde("~", lookup); got != root {
		t.Fatal(got)
	}
	if got := ExpandKubeconfigTilde("~bob/config", lookup); got != "~bob/config" {
		t.Fatal(got)
	}
	unknown := func(string) (string, bool) { return "", false }
	if ExpandKubeconfigTilde("~/x", unknown) != "~/x" {
		t.Fatal("unknown home expanded")
	}
}
func TestClusterAWSRowEnvironmentAndActualLookup(t *testing.T) {
	params := map[string]any{"access_key_id": "AKIAEXAMPLE", "endpoint_url": "http://localhost:4566"}
	secret := `{"secret_access_key":"private-fixture","session_token":"tok"}`
	env := AWSEnvFromRow("access_keys", nil, "us-east-1", params, &secret)
	entries := map[string]string{}
	for _, kv := range env {
		entries[kv[0]] = kv[1]
	}
	if entries["AWS_ACCESS_KEY_ID"] != "AKIAEXAMPLE" || entries["AWS_SECRET_ACCESS_KEY"] != "private-fixture" || entries["AWS_SESSION_TOKEN"] != "tok" || entries["AWS_ENDPOINT_URL"] != "http://localhost:4566" {
		t.Fatal("fixture credential fields missing")
	}
	if _, ok := entries["AWS_PROFILE"]; ok {
		t.Fatal("blank profile")
	}
	store := clusterStore(t)
	ctx := context.Background()
	_, e := store.Writer.ExecContext(ctx, `INSERT INTO aws_accounts(id,name,auth_mode,profile,region,params_json,secret_ref,created_at,updated_at) VALUES('aws','private','profile','dev-sso','eu-west-1','{}','private-ref','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`)
	if e != nil {
		t.Fatal(e)
	}
	secrets := &clusterSecrets{value: secret}
	cluster := Cluster{Source: EKS, AWSAccountID: ptr("aws")}
	env, e = AWSEnvFor(ctx, store, secrets, cluster)
	if e != nil || secrets.gets != 1 {
		t.Fatal(e, secrets.gets)
	}
	entries = map[string]string{}
	for _, kv := range env {
		entries[kv[0]] = kv[1]
	}
	if entries["AWS_PROFILE"] != "dev-sso" || entries["AWS_REGION"] != "eu-west-1" {
		t.Fatal(entries)
	}
	secrets.err = errors.New("injected secret read error")
	if _, e = AWSEnvFor(ctx, store, secrets, cluster); e == nil {
		t.Fatal("secret error swallowed")
	}
	cluster.AWSAccountID = ptr("missing")
	if env, e = AWSEnvFor(ctx, store, secrets, cluster); e != nil || len(env) != 0 {
		t.Fatal(env, e)
	}
	cluster.Source = Imported
	if env, e = AWSEnvFor(ctx, nil, secrets, cluster); e != nil || len(env) != 0 {
		t.Fatal(env, e)
	}
}

func TestClusterEmptyReadPathAndFileAllowlistUTF8(t *testing.T) {
	if _, e := readableKubeconfig(""); e == nil || !strings.Contains(e.Error(), "kubeconfig file not found:") {
		t.Fatal("empty source path canonicalization", e)
	}
	root := t.TempDir()
	path := filepath.Join(root, "config")
	yaml := "contexts:\n- name: safe\n  context: {user: safe}\nusers:\n- name: safe\n  user: {token: fixture}\n- name: bad\n  user:\n    exec: {command: sh, args: [-c, bad]}\n"
	if e := os.WriteFile(path, []byte(yaml), 0600); e != nil {
		t.Fatal(e)
	}
	if e := CheckKubeconfigFile(path, ptr("safe")); e != nil {
		t.Fatal(e)
	}
	errorKind(t, CheckKubeconfigFile(path, nil), core.Invalid)
	if e := os.WriteFile(path, []byte{0xff}, 0600); e != nil {
		t.Fatal(e)
	}
	if e := CheckKubeconfigFile(path, nil); e == nil || !strings.Contains(e.Error(), "valid UTF-8") {
		t.Fatal(e)
	}
}

func TestClusterCapabilitiesCacheTypingAndConcurrentSourceProbe(t *testing.T) {
	expected := Capabilities{ServerVersion: ptr("v1.30.2"), MetricsServer: true, ArgoCD: true, CheckedAt: chronotime.Now()}
	raw, e := json.Marshal(expected)
	if e != nil {
		t.Fatal(e)
	}
	back, ok := parseCapabilities(raw)
	if !ok || !back.MetricsServer || !back.ArgoCD || back.ArgoRollouts {
		t.Fatal(back, ok)
	}
	if _, ok = parseCapabilities([]byte(`{"checked_at":"2030-01-01T00:00:00Z"}`)); ok {
		t.Fatal("source missing required booleans accepted")
	}
	// Value deserialization before the typed cache decoder makes last keys win.
	if back, ok = parseCapabilities([]byte(`{"metrics_server":"ignored","metrics_server":true,"argo_rollouts":false,"argocd":false,"checked_at":"2030-01-01T00:00:00Z"}`)); !ok || !back.MetricsServer {
		t.Fatal(back, ok)
	}
	started := make(chan struct{}, 3)
	release := make(chan struct{})
	k := NewKubectl("private-kubectl", Cluster{}, nil)
	k.Executor = executorFunc(func(_ context.Context, inv Invocation) (CLIOutput, error) {
		started <- struct{}{}
		<-release
		joined := strings.Join(inv.Args, " ")
		switch {
		case strings.Contains(joined, "api-resources"):
			return CLIOutput{Stdout: "rollouts.argoproj.io\napplications.argoproj.io"}, nil
		case strings.Contains(joined, "--raw"):
			return CLIOutput{Stdout: "not required to be JSON"}, nil
		default:
			return CLIOutput{Stdout: `{"serverVersion":{"gitVersion":"v1.30.2"}}`}, nil
		}
	})
	var caps Capabilities
	var probeErr error
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); caps, probeErr = ProbeCapabilities(context.Background(), k) }()
	for n := 0; n < 3; n++ {
		select {
		case <-started:
		case <-time.After(time.Second):
			close(release)
			wg.Wait()
			t.Fatal("capability probes were not concurrent")
		}
	}
	close(release)
	wg.Wait()
	if probeErr != nil || caps.ServerVersion == nil || *caps.ServerVersion != "v1.30.2" || !caps.MetricsServer || !caps.ArgoRollouts || !caps.ArgoCD {
		t.Fatal(caps, probeErr)
	}
	k.Executor = executorFunc(func(context.Context, Invocation) (CLIOutput, error) {
		return CLIOutput{}, core.Error{Kind: core.Invalid, Detail: NotInstalledMessageKubectl}
	})
	_, e = ProbeCapabilities(context.Background(), k)
	errorKind(t, e, core.Invalid)
}

type clusterSecrets struct {
	value string
	gets  int
	err   error
}

func (s *clusterSecrets) Get(string) (string, bool, error) { s.gets++; return s.value, true, s.err }
func (s *clusterSecrets) Put(string, string) error         { return errors.New("unexpected write") }
func (s *clusterSecrets) Delete(string) error              { return errors.New("unexpected delete") }
