package connectionruntime

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"otto/internal/connectionsrepo"
	"otto/internal/sshplan"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func profile(k connectionsrepo.ConnectionKind, p string) connectionsrepo.Connection {
	return connectionsrepo.Connection{ID: "fixture", Kind: k, Params: json.RawMessage(p)}
}
func TestProbePlanAndEOFContracts(t *testing.T) {
	for _, tc := range []struct {
		k        connectionsrepo.ConnectionKind
		p, stdin string
		args     []string
	}{
		{connectionsrepo.SSH, `{"host":"fixture.invalid","user":"dev"}`, "", []string{"-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=accept-new", "-o", "ConnectTimeout=5"}},
		{connectionsrepo.Mysql, `{"host":"fixture.invalid"}`, "SELECT 1;\n", nil},
		{connectionsrepo.Postgres, `{"host":"fixture.invalid"}`, "SELECT 1;\n", nil},
		{connectionsrepo.Clickhouse, `{"host":"fixture.invalid"}`, "SELECT 1;\n", nil},
		{connectionsrepo.Redis, `{"host":"fixture.invalid"}`, "PING\n", nil},
		{connectionsrepo.Mongodb, `{"conn_string":"mongodb://fixture.invalid"}`, "", nil},
		{connectionsrepo.Custom, `{"command_template":"fixture-command arg"}`, "", nil},
	} {
		t.Run(string(tc.k), func(t *testing.T) {
			called := false
			executor := ExecutorFunc(func(ctx context.Context, s sshplan.CommandSpec, input []byte) (Output, error) {
				called = true
				if string(input) != tc.stdin {
					t.Fatalf("input %q", input)
				}
				d, ok := ctx.Deadline()
				if !ok || time.Until(d) > 10*time.Second || time.Until(d) < 9*time.Second {
					t.Fatal("source10s deadline", d)
				}
				if tc.args != nil && !reflect.DeepEqual(s.Args[:len(tc.args)], tc.args) {
					t.Fatal(s.Args)
				}
				if tc.k == connectionsrepo.SSH && s.Args[len(s.Args)-1] != "exit" {
					t.Fatal(s.Args)
				}
				if tc.k == connectionsrepo.Mongodb && !reflect.DeepEqual(s.Args[len(s.Args)-3:], []string{"--quiet", "--eval", "db.runCommand({ping:1})"}) {
					t.Fatal(s.Args)
				}
				return Output{ExitCode: 0}, nil
			})
			r, e := Probe(context.Background(), profile(tc.k, tc.p), nil, Options{Executor: executor})
			if e != nil || !called || !r.OK || r.Message != "ok" || r.LatencyMS == nil {
				t.Fatal(r, e)
			}
		})
	}
}
func TestNoTargetNeverRunsShell(t *testing.T) {
	for _, k := range []connectionsrepo.ConnectionKind{connectionsrepo.SSH, connectionsrepo.Mysql, connectionsrepo.Redis, connectionsrepo.Mongodb, connectionsrepo.Clickhouse, connectionsrepo.Postgres, connectionsrepo.Custom} {
		r, e := Probe(context.Background(), profile(k, `{}`), nil, Options{Executor: ExecutorFunc(func(context.Context, sshplan.CommandSpec, []byte) (Output, error) {
			t.Fatal("missing target executed")
			return Output{}, nil
		})})
		if e != nil || r.OK || r.LatencyMS != nil || !strings.Contains(r.Message, "nothing to test") {
			t.Fatal(k, r, e)
		}
	}
}
func TestProbeFailureDiagnosisRedactionAndTimeout(t *testing.T) {
	cases := []struct {
		name string
		out  Output
		err  error
		want string
		hint bool
	}{
		{"stderr", Output{ExitCode: 2, Stderr: []byte("\n mongo mongodb://user:fixturepass@host/db --password fixturepass -p fixturepass --password=fixturepass\nignored")}, nil, "mongo mongodb://host/db --password <redacted> -p <redacted> --password=<redacted>", false},
		{"spawn", Output{}, &os.PathError{Op: "fork/exec", Path: "fixture", Err: os.ErrNotExist}, "failed to start", true},
		{"wait", Output{}, errors.New("fixture wait"), "process error: fixture wait", false},
		{"timeout", Output{}, context.DeadlineExceeded, "timed out after 10s", true},
		{"empty", Output{ExitCode: 7}, nil, "exited with exit status: 7", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r, e := Probe(context.Background(), profile(connectionsrepo.Custom, `{"command_template":"fixture"}`), nil, Options{Executor: ExecutorFunc(func(context.Context, sshplan.CommandSpec, []byte) (Output, error) { return tc.out, tc.err })})
			if e != nil || r.OK || !strings.Contains(r.Message, tc.want) || (r.Hint != nil) != tc.hint || strings.Contains(r.Message, "fixturepass") {
				t.Fatal(r, e)
			}
			if tc.name == "timeout" && (r.LatencyMS == nil || *r.LatencyMS != 10000) {
				t.Fatal(r)
			}
		})
	}
	r, e := Probe(context.Background(), profile(connectionsrepo.SSH, `{"host":"fixture.invalid"}`), nil, Options{Executor: ExecutorFunc(func(context.Context, sshplan.CommandSpec, []byte) (Output, error) {
		return Output{ExitCode: 255, Stderr: []byte("Warning: Permanently added 'fixture'\n** WARNING: noise\ndev@fixture: Permission denied (publickey).\nConnection to fixture closed.\n")}, nil
	})})
	if e != nil || r.Message != "dev@fixture: Permission denied (publickey)." || r.Hint == nil || !strings.Contains(*r.Hint, "ssh-add") {
		t.Fatal(r, e)
	}
}
func TestOSExecutorFixture(t *testing.T) {
	if os.Getenv("OTTO_PROBE_FIXTURE") == "1" {
		input, _ := io.ReadAll(os.Stdin)
		switch os.Getenv("OTTO_PROBE_ACTION") {
		case "sleep":
			time.Sleep(time.Minute)
		case "exit":
			os.Stderr.WriteString("fixture failure\n")
			os.Exit(7)
		default:
			os.Stdout.Write(input)
			os.Stdout.WriteString(os.Getenv("OTTO_PROBE_VALUE"))
		}
		os.Exit(0)
	}
	spec := sshplan.CommandSpec{Program: os.Args[0], Args: []string{"-test.run=^TestOSExecutorFixture$"}, Env: [][2]string{{"OTTO_PROBE_FIXTURE", "1"}, {"OTTO_PROBE_VALUE", "environment"}}}
	out, e := (OSExecutor{}).Run(context.Background(), spec, []byte("EOF-input:"))
	if e != nil || out.ExitCode != 0 || string(out.Stdout) != "EOF-input:environment" {
		t.Fatal(out, e)
	}
	spec.Env = append(spec.Env, [2]string{"OTTO_PROBE_ACTION", "exit"})
	out, e = (OSExecutor{}).Run(context.Background(), spec, nil)
	if e != nil || out.ExitCode != 7 || string(out.Stderr) != "fixture failure\n" {
		t.Fatal(out, e)
	}
	spec.Env[len(spec.Env)-1][1] = "sleep"
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	started := time.Now()
	_, e = (OSExecutor{}).Run(ctx, spec, nil)
	if !errors.Is(e, context.DeadlineExceeded) || time.Since(started) > 2*time.Second {
		t.Fatal("child not promptly killed/reaped", e, time.Since(started))
	}
}
func TestKeyPermissionsOutsideWorkspaceAndTilde(t *testing.T) {
	home := t.TempDir()
	key := filepath.Join(home, "key")
	if e := os.WriteFile(key, []byte("fake non-key"), 0644); e != nil {
		t.Fatal(e)
	}
	// Deliberately create an insecure fixture independent of the process umask.
	if e := os.Chmod(key, 0644); e != nil {
		t.Fatal(e)
	}
	params := json.RawMessage(`{"ssh":{"identity_file":"~/key"}}`)
	warning := KeyPermissionsWarning(params, home)
	if warning == nil || !strings.Contains(*warning, "chmod 600 ~/key") {
		t.Fatal(warning)
	}
	if e := os.Chmod(key, 0600); e != nil {
		t.Fatal(e)
	}
	if KeyPermissionsWarning(params, home) != nil {
		t.Fatal("secure file warned")
	}
}
