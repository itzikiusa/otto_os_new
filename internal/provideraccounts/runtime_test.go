package provideraccounts

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"otto/internal/accountsrepo"
	"otto/internal/chronotime"
	"otto/internal/core"
)

func kind(t *testing.T, e error, k core.Kind) {
	t.Helper()
	var v core.Error
	if !errors.As(e, &v) || v.Kind != k {
		t.Fatalf("expected kind %v got %v", k, e)
	}
}
func account(provider string) accountsrepo.ProviderAccount {
	return accountsrepo.ProviderAccount{ID: "A", Provider: provider, Label: "Work", CreatedAt: chronotime.Now()}
}
func TestSafeHomeAndPermissions(t *testing.T) {
	root := t.TempDir()
	for _, id := range []string{"", ".", "..", "../escape", "a/b", "a\\b", "a\x00b"} {
		_, e := AccountHome(root, id)
		kind(t, e, core.Invalid)
	}
	home, e := AccountHome(root, "A")
	if e != nil || home != filepath.Join(root, "A") {
		t.Fatal(home, e)
	}
	if e = PrepareHome(home); e != nil {
		t.Fatal(e)
	}
	info, e := os.Stat(home)
	if e != nil || info.Mode().Perm() != 0700 {
		t.Fatal("private home", e)
	}
	if e = PrepareHome(home); e != nil {
		t.Fatal(e)
	}
	link := filepath.Join(root, "link")
	if e = os.Symlink(home, link); e != nil {
		t.Fatal(e)
	}
	kind(t, PrepareHome(link), core.Invalid)
	file := filepath.Join(root, "file")
	if e = os.WriteFile(file, []byte("fixture"), 0600); e != nil {
		t.Fatal(e)
	}
	kind(t, PrepareHome(file), core.Internal)
}
func TestNativeArgsAndIsolation(t *testing.T) {
	for _, provider := range []string{"claude", "codex"} {
		a := account(provider)
		spec := CommandSpec{Program: provider, Args: []string{"--resume", "argument; $(literal)"}, Env: []EnvVar{{"OPENAI_API_KEY", "fixture-only"}, {"CODEX_HOME", "/wrong"}, {"CLAUDE_CONFIG_DIR", "/wrong"}, {"KEEP", "yes"}}}
		if e := ApplyAccount(&spec, a, "/fixture/account", func(string) (string, bool) { return "", false }); e != nil {
			t.Fatal(e)
		}
		if spec.Program != "/usr/bin/env" {
			t.Fatal(spec.Program)
		}
		for _, env := range spec.Env {
			if env.Value == "fixture-only" || env.Value == "/wrong" {
				t.Fatal("alternate authentication survived")
			}
		}
		if !reflect.DeepEqual(spec.Args[len(spec.Args)-2:], []string{"--resume", "argument; $(literal)"}) {
			t.Fatal("args altered")
		}
		expected := []string{"auth", "login", "--claudeai"}
		if provider == "codex" {
			expected = []string{"login"}
			if !strings.Contains(strings.Join(spec.Args, " "), `forced_login_method="chatgpt"`) {
				t.Fatal("subscription override absent")
			}
		}
		got, e := LoginArgs(provider)
		if e != nil || !reflect.DeepEqual(got, expected) {
			t.Fatal(got, e)
		}
	}
	_, e := LoginArgs("shell")
	kind(t, e, core.Invalid)
}
func TestRoutingPolicyAndConfigForms(t *testing.T) {
	none := func(string) (string, bool) { return "", false }
	for _, k := range []string{"CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX", "CLAUDE_CODE_USE_FOUNDRY", "ANTHROPIC_BASE_URL", "OPENAI_BASE_URL"} {
		for _, v := range []string{"1", " true ", "https://company.invalid", " 0 "} {
			spec := CommandSpec{Program: "claude"}
			e := ValidateAccount(spec, account("claude"), func(key string) (string, bool) { return v, key == k })
			kind(t, e, core.Invalid)
		}
		for _, v := range []string{"", " ", "0", "false", "FALSE"} {
			if e := ValidateAccount(CommandSpec{}, account("claude"), func(key string) (string, bool) { return v, key == k }); e != nil {
				t.Fatal(e)
			}
		}
		spec := CommandSpec{Env: []EnvVar{{k, "1"}, {k, "0"}}}
		if e := ValidateAccount(spec, account("claude"), none); e != nil {
			t.Fatal("last explicit env must win", e)
		}
	}
	for _, args := range [][]string{{"-c", `forced_login_method="api"`}, {`--config=cli_auth_credentials_store="file"`}, {`-cmodel_provider="thirdparty"`}, {"--config", ` model_provider = 'other' `}} {
		spec := CommandSpec{Program: "codex", Args: args}
		before := append([]string(nil), spec.Args...)
		kind(t, ApplyAccount(&spec, account("codex"), "/fixture", none), core.Invalid)
		if spec.Program != "codex" || !reflect.DeepEqual(spec.Args, before) {
			t.Fatal("failed validation mutated spec")
		}
	}
	for _, args := range [][]string{{"-c", `forced_login_method="chatgpt"`}, {"--config", `model_provider='openai'`}, {`-ccli_auth_credentials_store="keyring"`}, {"-c"}, {"--config=other=value"}} {
		if e := ValidateAccount(CommandSpec{Args: args}, account("codex"), none); e != nil {
			t.Fatal(e)
		}
	}
}

type fakeRepo struct{ calls atomic.Int32 }

func (r *fakeRepo) Get(_ context.Context, owner, id string) (accountsrepo.ProviderAccount, error) {
	r.calls.Add(1)
	if owner != "alice" || id != "A" {
		return accountsrepo.ProviderAccount{}, core.Error{Kind: core.NotFound, Detail: "fixture"}
	}
	return account("claude"), nil
}
func TestStatusSingleFlightTTLAndOwnerIsolation(t *testing.T) {
	var runs atomic.Int32
	repo := &fakeRepo{}
	var clock atomic.Int64
	clock.Store(time.Now().UnixNano())
	runtime := New(Options{DataDir: t.TempDir(), Accounts: repo, Program: func(string) (string, bool) { return "/fixture/claude", true }, Inherited: func(string) (string, bool) { return "", false }, Now: func() time.Time { return time.Unix(0, clock.Load()) }, Run: func(ctx context.Context, spec CommandSpec) (ProcessOutput, error) {
		runs.Add(1)
		deadline, ok := ctx.Deadline()
		if !ok || time.Until(deadline) > 10*time.Second {
			t.Error("missing 10s deadline")
		}
		return ProcessOutput{Success: true, Stdout: []byte(`{"loggedIn":true,"private":"fixture-never-return"}`)}, nil
	}})
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got, e := runtime.Status(context.Background(), "alice", "A")
			if e != nil || !got.SignedIn {
				t.Errorf("status %v %v", got, e)
			}
		}()
	}
	wg.Wait()
	if runs.Load() != 1 {
		t.Fatalf("singleflight runs %d", runs.Load())
	}
	clock.Add(int64(15 * time.Second))
	got, e := runtime.Status(context.Background(), "alice", "A")
	if e != nil || !got.SignedIn || runs.Load() != 2 {
		t.Fatal("TTL expiry")
	}
	runtime.InvalidateStatus("alice", "A")
	_, e = runtime.Status(context.Background(), "alice", "A")
	if e != nil || runs.Load() != 3 {
		t.Fatal("login invalidation")
	}
	_, e = runtime.Status(context.Background(), "bob", "A")
	kind(t, e, core.NotFound)
	if runs.Load() != 3 {
		t.Fatal("foreign owner reached runner")
	}
	raw, _ := json.Marshal(got)
	if string(raw) != `{"signed_in":true}` {
		t.Fatalf("status payload: %s", raw)
	}
}
func TestStatusFailuresNotCachedAndClaudeBooleanRequired(t *testing.T) {
	var runs int
	out := ProcessOutput{Success: true, Stdout: []byte(`not-json`)}
	runErr := error(nil)
	r := New(Options{DataDir: t.TempDir(), Accounts: &fakeRepo{}, Program: func(string) (string, bool) { return "fixture", true }, Inherited: func(string) (string, bool) { return "", false }, Run: func(context.Context, CommandSpec) (ProcessOutput, error) { runs++; return out, runErr }})
	v, e := r.Status(context.Background(), "alice", "A")
	if e != nil || v.SignedIn {
		t.Fatal("invalid Claude JSON should be false")
	}
	r.InvalidateStatus("alice", "A")
	runErr = errors.New("private output must never escape")
	_, e = r.Status(context.Background(), "alice", "A")
	kind(t, e, core.Upstream)
	if strings.Contains(e.Error(), "private output") {
		t.Fatal("runner detail exposed")
	}
	_, e = r.Status(context.Background(), "alice", "A")
	if e == nil || runs != 3 {
		t.Fatal("failure cached")
	}
	runErr = context.DeadlineExceeded
	_, e = r.Status(context.Background(), "alice", "A")
	kind(t, e, core.Upstream)
	if !strings.Contains(e.Error(), "timed out") {
		t.Fatal(e)
	}
}

type accountGetter func(context.Context, string, string) (accountsrepo.ProviderAccount, error)

func (f accountGetter) Get(ctx context.Context, owner, id string) (accountsrepo.ProviderAccount, error) {
	return f(ctx, owner, id)
}
func TestAccountSpecAndCodexStatus(t *testing.T) {
	root := t.TempDir()
	repo := accountGetter(func(context.Context, string, string) (accountsrepo.ProviderAccount, error) {
		return account("codex"), nil
	})
	r := New(Options{DataDir: root, Accounts: repo, Program: func(string) (string, bool) { return "fixture-codex", true }, Inherited: func(string) (string, bool) { return "", false }, Run: func(_ context.Context, s CommandSpec) (ProcessOutput, error) {
		if s.Program != "/usr/bin/env" || !reflect.DeepEqual(s.Args[len(s.Args)-2:], []string{"login", "status"}) {
			t.Fatal("status command changed")
		}
		return ProcessOutput{Success: true, Stdout: []byte("private provider output")}, nil
	}})
	spec, e := r.AccountSpec(account("codex"), []string{"login"})
	if e != nil {
		t.Fatal(e)
	}
	expected := filepath.Join(root, "provider-accounts", "A")
	if spec.Cwd == nil || *spec.Cwd != expected {
		t.Fatal("canonical home")
	}
	v, e := r.Status(context.Background(), "alice", "A")
	if e != nil || !v.SignedIn {
		t.Fatal("Codex status relies on exit code only", e)
	}
	r = New(Options{DataDir: root, Accounts: repo, Program: func(string) (string, bool) { return "", false }})
	_, e = r.AccountSpec(account("codex"), nil)
	kind(t, e, core.Invalid)
}

func TestClaudeStatusJSONKeyIsCaseSensitive(t *testing.T) {
	for _, body := range []string{`{"LoggedIn":true}`, `{"loggedin":true}`, `{"loggedIn":"true"}`, `{"loggedIn":false}`, `{"loggedIn":true}`} {
		t.Run(body, func(t *testing.T) {
			r := New(Options{DataDir: t.TempDir(), Accounts: &fakeRepo{}, Program: func(string) (string, bool) { return "fixture", true }, Inherited: func(string) (string, bool) { return "", false }, Run: func(context.Context, CommandSpec) (ProcessOutput, error) {
				return ProcessOutput{Success: true, Stdout: []byte(body)}, nil
			}})
			v, e := r.Status(context.Background(), "alice", "A")
			if e != nil || v.SignedIn != (body == `{"loggedIn":true}`) {
				t.Fatal("case-sensitive boolean status", v, e)
			}
		})
	}
}
func TestRoutingFalseUsesASCIIOnly(t *testing.T) {
	e := ValidateAccount(CommandSpec{}, account("claude"), func(k string) (string, bool) { return "falſe", k == "CLAUDE_CODE_USE_VERTEX" })
	kind(t, e, core.Invalid)
}

func TestEveryAlternativeCredentialRemovedWithoutMutatingCallerArgs(t *testing.T) {
	keys := []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN", "OPENAI_API_KEY", "CODEX_API_KEY", "CODEX_ACCESS_TOKEN"}
	spec := CommandSpec{Program: "fixture", Args: []string{"login"}, Env: []EnvVar{{"KEEP", "keep"}}}
	for _, k := range keys {
		spec.Env = append(spec.Env, EnvVar{k, "fixture-only"})
	}
	if e := ApplyAccount(&spec, account("claude"), "/fixture", func(string) (string, bool) { return "", false }); e != nil {
		t.Fatal(e)
	}
	for i, k := range keys {
		if spec.Args[2*i] != "-u" || spec.Args[2*i+1] != k {
			t.Fatal("missing inherited auth removal")
		}
	}
	for _, v := range spec.Env {
		for _, k := range keys {
			if v.Key == k {
				t.Fatal("explicit auth survived")
			}
		}
	}
}
func TestExistingHomeModePreserved(t *testing.T) {
	home := filepath.Join(t.TempDir(), "existing")
	if e := os.Mkdir(home, 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.Chmod(home, 0750); e != nil {
		t.Fatal(e)
	}
	if e := PrepareHome(home); e != nil {
		t.Fatal(e)
	}
	info, e := os.Stat(home)
	if e != nil || info.Mode().Perm() != 0750 {
		t.Fatal("existing mode must not change", e)
	}
}

func TestStatusRejectsInvalidSerdeValueEvenInUnusedFields(t *testing.T) {
	bodies := []string{`{"loggedIn":true,"unused":"\ud800"}`, `{"loggedIn":true,"unused":1e400}`, `{"loggedIn":true,"unused":"` + string([]byte{0xff}) + `"}`}
	for _, body := range bodies {
		r := New(Options{DataDir: t.TempDir(), Accounts: &fakeRepo{}, Program: func(string) (string, bool) { return "fixture", true }, Inherited: func(string) (string, bool) { return "", false }, Run: func(context.Context, CommandSpec) (ProcessOutput, error) {
			return ProcessOutput{Success: true, Stdout: []byte(body)}, nil
		}})
		v, e := r.Status(context.Background(), "alice", "A")
		if e != nil || v.SignedIn {
			t.Fatal("source Value parser must reject invalid unused stdout content", v, e)
		}
	}
}
