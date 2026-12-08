package k8s

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"otto/internal/core"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestExecCredentialAndInvocationSourceCases(t *testing.T) {
	token, expires, e := ParseExecCredential(`{"kind":"ExecCredential","status":{"expirationTimestamp":"2030-01-01T00:14:00Z","token":"private-fixture"}}`)
	if e != nil || token != "private-fixture" || expires == nil || !expires.After(time.Now()) {
		t.Fatal("credential parse", e)
	}
	for _, raw := range []string{`{"status":{}}`, "not json", ""} {
		if _, _, e = ParseExecCredential(raw); e == nil {
			t.Fatal(raw)
		}
	}
	_, expires, e = ParseExecCredential(`{"status":{"token":"x","expirationTimestamp":"2016-12-31T23:59:60Z"}}`)
	if e != nil || expires == nil || !expires.Equal(time.Date(2017, 1, 1, 0, 0, 0, 0, time.UTC)) {
		t.Fatal(expires, e)
	}
	command, args, env, e := ExecInvocation(map[string]any{"command": "aws", "args": []any{"--region", "eu-west-1", "eks", "get-token", 12}, "env": []any{map[string]any{"name": "AWS_PROFILE", "value": "dev"}, map[string]any{"name": "ignored"}}})
	if e != nil || command != "aws" || args[3] != "get-token" || len(args) != 4 || !reflect.DeepEqual(env, [][2]string{{"AWS_PROFILE", "dev"}}) {
		t.Fatal(command, args, env, e)
	}
	if _, _, _, e = ExecInvocation(map[string]any{"args": []any{}}); e == nil {
		t.Fatal("missing command")
	}
}
func tokenFixture(t *testing.T, executor Executor) (*TokenCache, Cluster) {
	t.Helper()
	root := t.TempDir()
	kc := filepath.Join(root, "config")
	if e := os.WriteFile(kc, []byte("private fixture"), 0600); e != nil {
		t.Fatal(e)
	}
	cache, e := NewTokenCache(TokenOptions{DataDir: filepath.Join(root, "data"), Executor: executor, LookupEnv: func(string) (string, bool) { return "", false }, Home: &root})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(cache.Close)
	return cache, Cluster{ID: "c/1", Source: Kubeconfig, KubeconfigPath: &kc, ContextName: "ctx"}
}
func tokenView(command string) string {
	return `{"contexts":[{"name":"ctx","context":{"user":"u","cluster":"k"}}],"users":[{"name":"u","user":{"exec":{"apiVersion":"client.authentication.k8s.io/v1beta1","command":"` + command + `","args":["eks","get-token"],"env":[{"name":"AWS_PROFILE","value":"plugin-profile"}]}}}],"clusters":[{"name":"k","cluster":{"server":"https://private.invalid"}}]}`
}
func TestTokenCachePositiveSingleFlightExpiryPrivacyAndForget(t *testing.T) {
	var calls atomic.Int32
	executor := executorFunc(func(_ context.Context, inv Invocation) (CLIOutput, error) {
		calls.Add(1)
		if inv.Program == "private-kubectl" {
			if !strings.Contains(strings.Join(inv.Args, " "), "config view --minify --flatten --raw -o json --context ctx") {
				t.Fatal(inv.Args)
			}
			return CLIOutput{Stdout: tokenView("aws")}, nil
		}
		if inv.Program != "aws" {
			t.Fatal(inv.Program)
		}
		if len(inv.Env) < 3 || inv.Env[0] != [2]string{"AWS_PROFILE", "account-profile"} || inv.Env[1] != [2]string{"AWS_PROFILE", "plugin-profile"} || inv.Env[len(inv.Env)-1][0] != "KUBERNETES_EXEC_INFO" {
			t.Fatal("plugin environment order")
		}
		return CLIOutput{Stdout: `{"status":{"token":"private-token-fixture","expirationTimestamp":"2030-01-01T00:14:00Z"}}`}, nil
	})
	cache, cluster := tokenFixture(t, executor)
	now := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	cache.now = func() time.Time { return now }
	var wg sync.WaitGroup
	paths := make([]*string, 12)
	for n := range paths {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			path, e := cache.OverlayFor(context.Background(), "private-kubectl", cluster, [][2]string{{"AWS_PROFILE", "account-profile"}})
			if e != nil {
				t.Error(e)
			}
			paths[n] = path
		}(n)
	}
	wg.Wait()
	if calls.Load() != 2 {
		t.Fatal(calls.Load())
	}
	for _, path := range paths {
		if path == nil || *path != *paths[0] {
			t.Fatal("singleflight overlay missing")
		}
	}
	path := *paths[0]
	info, e := os.Stat(path)
	if e != nil || info.Mode().Perm() != 0600 || !strings.HasPrefix(filepath.Base(path), "eks-c_1") {
		t.Fatal(info, e)
	}
	dirInfo, e := os.Stat(filepath.Dir(path))
	if e != nil || dirInfo.Mode().Perm() != 0700 {
		t.Fatal(dirInfo, e)
	}
	raw, e := os.ReadFile(path)
	if e != nil {
		t.Fatal(e)
	}
	var overlay map[string]any
	if e = json.Unmarshal(raw, &overlay); e != nil {
		t.Fatal(e)
	}
	u := overlay["users"].([]any)[0].(map[string]any)["user"].(map[string]any)
	if len(u) != 1 || u["token"] != "private-token-fixture" || strings.Contains(string(raw), `"exec"`) {
		t.Fatal("overlay did not replace user auth")
	}
	now = now.Add(13*time.Minute - time.Nanosecond)
	if cache.Cached(cluster) == nil {
		t.Fatal("early token expiry")
	}
	now = now.Add(time.Nanosecond)
	if cache.Cached(cluster) != nil {
		t.Fatal("refresh margin boundary ignored")
	}
	cache.Forget(cluster.ID)
	if _, e = os.Stat(path); !os.IsNotExist(e) {
		t.Fatal("token file survived forget", e)
	}
}
func TestTokenNegativeFingerprintRefusalAndTransientRetry(t *testing.T) {
	calls := 0
	executor := executorFunc(func(context.Context, Invocation) (CLIOutput, error) {
		calls++
		return CLIOutput{Stdout: `{"users":[{"name":"u","user":{"token":"static-fixture"}}]}`}, nil
	})
	cache, c := tokenFixture(t, executor)
	now := time.Now()
	cache.now = func() time.Time { return now }
	if path, e := cache.OverlayFor(context.Background(), "private-kubectl", c, nil); e != nil || path != nil {
		t.Fatal(path, e)
	}
	if path, e := cache.OverlayFor(context.Background(), "nonexistent-program", c, nil); e != nil || path != nil || calls != 1 {
		t.Fatal(path, e, calls)
	}
	if e := os.Chtimes(*c.KubeconfigPath, now.Add(time.Hour), now.Add(time.Hour)); e != nil {
		t.Fatal(e)
	}
	if _, e := cache.OverlayFor(context.Background(), "private-kubectl", c, nil); e != nil || calls != 2 {
		t.Fatal(e, calls)
	}
	cache.Forget(c.ID)
	calls = 0
	cache.executor = executorFunc(func(_ context.Context, inv Invocation) (CLIOutput, error) {
		calls++
		if inv.Program != "private-kubectl" {
			t.Fatal("disallowed plugin executed")
		}
		return CLIOutput{Stdout: tokenView("/private/evil.sh")}, nil
	})
	_, e := cache.OverlayFor(context.Background(), "private-kubectl", c, nil)
	errorKind(t, e, core.Invalid)
	_, e = cache.OverlayFor(context.Background(), "nonexistent", c, nil)
	errorKind(t, e, core.Invalid)
	if calls != 1 {
		t.Fatal(calls)
	}
	cache.Forget(c.ID)
	calls = 0
	cache.executor = executorFunc(func(context.Context, Invocation) (CLIOutput, error) {
		calls++
		return CLIOutput{}, errors.New("private transient failure")
	})
	if _, e := cache.OverlayFor(context.Background(), "private-kubectl", c, nil); e != nil {
		t.Fatal(e)
	}
	now = now.Add(119 * time.Second)
	_, _ = cache.OverlayFor(context.Background(), "private-kubectl", c, nil)
	if calls != 1 {
		t.Fatal("early transient retry", calls)
	}
	now = now.Add(time.Second)
	_, _ = cache.OverlayFor(context.Background(), "private-kubectl", c, nil)
	if calls != 2 {
		t.Fatal("missing transient retry", calls)
	}
}

func TestTokenFallbackClassificationAndAtomicReplace(t *testing.T) {
	for _, tc := range []struct {
		name, view, credential string
		hold                   time.Duration
		pluginCalls            int
	}{{"empty view", "", "", TokenRetryAfter, 0}, {"static user", `{"users":[{"user":{"token":"fixture"}}]}`, "", TokenNotApplicableFor, 0}, {"cluster-info", strings.Replace(tokenView("aws"), `"apiVersion":`, `"provideClusterInfo":true,"apiVersion":`, 1), "", TokenNotApplicableFor, 0}, {"client certificate", tokenView("aws"), `{"status":{"clientCertificateData":"fixture"}}`, TokenNotApplicableFor, 1}, {"malformed credential", tokenView("aws"), "not JSON private-token-fixture", TokenRetryAfter, 1}, {"already expiring", tokenView("aws"), `{"status":{"token":"fixture","expirationTimestamp":"2000-01-01T00:00:00Z"}}`, TokenRetryAfter, 1}} {
		t.Run(tc.name, func(t *testing.T) {
			pluginCalls := 0
			cache, c := tokenFixture(t, executorFunc(func(_ context.Context, inv Invocation) (CLIOutput, error) {
				if inv.Program == "private-kubectl" {
					return CLIOutput{Stdout: tc.view}, nil
				}
				pluginCalls++
				return CLIOutput{Stdout: tc.credential}, nil
			}))
			now := time.Now()
			cache.now = func() time.Time { return now }
			if p, e := cache.OverlayFor(context.Background(), "private-kubectl", c, nil); e != nil || p != nil {
				t.Fatal(p, e)
			}
			entry := cache.entries[c.ID]
			if !entry.freshUntil.Equal(now.Add(tc.hold)) || entry.path != nil || pluginCalls != tc.pluginCalls {
				t.Fatal(entry.freshUntil.Sub(now), pluginCalls)
			}
			if tc.name == "already expiring" {
				if _, e := os.Stat(TokenOverlayPath(cache.dataDir, c.ID)); e != nil {
					t.Fatal("source writes overlay before checking expiry", e)
				}
			}
		})
	}
	dir := t.TempDir()
	path := TokenOverlayPath(dir, "c/1🌟")
	if !strings.HasSuffix(path, "eks-c_1_.json") {
		t.Fatal(path)
	}
	if e := writeTokenPrivate(path, []byte(`{}`)); e != nil {
		t.Fatal(e)
	}
	if e := writeTokenPrivate(path, []byte(`{"a":1}`)); e != nil {
		t.Fatal(e)
	}
	raw, e := os.ReadFile(path)
	if e != nil || string(raw) != `{"a":1}` {
		t.Fatal(string(raw), e)
	}
	if _, e = os.Stat(path + ".tmp"); !os.IsNotExist(e) {
		t.Fatal("atomic temp file survived", e)
	}
}
