package aws

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"otto/internal/core"
)

func privateCLI(t *testing.T) (string, []string) {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, "aws-private-fixture")
	script := `#!/bin/sh
case "$1" in
 env) printf '%s|%s|%s|%s' "${AWS_PROFILE-unset}" "$AWS_REGION" "$AWS_PAGER" "$HOME" ;;
 argv) shift; printf '%s\n' "$@" ;;
 json) printf '{"n":9007199254740993}' ;;
 stdin) cat ;;
 fail) printf '%s\nsecond line\n' "$2" >&2; exit 254 ;;
 sleep) sleep "$2" ;;
 peak) d="$(dirname "$0")"; touch "$d/live.$$"; ls "$d" | grep -c '^live\.' >> "$d/peaks"; sleep "$2"; rm -f "$d/live.$$" ;;
esac
`
	if e := os.WriteFile(bin, []byte(script), 0700); e != nil {
		t.Fatal(e)
	}
	return bin, []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "AWS_PROFILE=private-inherited-profile"}
}

func TestSourceCLIErrorClassificationAndRedaction(t *testing.T) {
	for _, s := range []string{"ExpiredToken", "ExpiredTokenException", "UnauthorizedSSOTokenError", "Error loading SSO Token", "The SSO session associated with this profile has expired", "Unable to locate credentials", "Token has expired and refresh failed", "The security token included in the request is expired", "InvalidClientTokenId"} {
		if ClassifyStderr(s) != LoginRequired {
			t.Fatal(s)
		}
	}
	for _, s := range []string{"AccessDenied", "AccessDeniedException", "UnauthorizedOperation", "not authorized to perform"} {
		if ClassifyStderr(s) != AccessDenied {
			t.Fatal(s)
		}
	}
	if ClassifyStderr("NoSuchBucket") != Other || ClassifyStderr("ExpiredToken AccessDenied") != LoginRequired {
		t.Fatal("source classification priority")
	}
	for _, test := range []struct {
		stderr  string
		kind    core.Kind
		message string
	}{{"Error loading SSO Token: x\nsecond line", core.Invalid, "login required: Error loading SSO Token: x"}, {"AccessDenied", core.Forbidden, "AccessDenied"}, {"", core.Invalid, "aws exited with status 254"}} {
		var e core.Error
		if !errors.As(ErrorFor(CLIOutput{Status: 254, Stderr: test.stderr}), &e) || e.Kind != test.kind || e.Detail != test.message {
			t.Fatalf("mapped error %+v", e)
		}
	}
	secret := "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY"
	token := "FQoGZXIvYXdzEBYaDDDDDDDD"
	out := RedactStderr("creds AKIAIOSFODNN7EXAMPLE / " + secret + " --session-token " + token + " failed")
	if strings.Contains(out, secret) || strings.Contains(out, token) || strings.Contains(out, "AKIAIOSFODNN7EXAMPLE") || !strings.Contains(out, "failed") {
		t.Fatal("credential leaked or message lost")
	}
	plain := "An error occurred (NoSuchBucket) when calling the ListObjectsV2 operation: arn:aws:s3:::my-bucket"
	if RedactStderr(plain) != plain {
		t.Fatal("nonsecret ARN changed")
	}
	if e := ErrorFor(CLIOutput{Status: 1, Stderr: strings.Repeat("é", 2200)}); len([]rune(e.(core.Error).Detail)) != 2000 {
		t.Fatal("source rune clip")
	}
}

func TestPrivateCLIUsesArgvStdinEnvAndExactJSONNumbers(t *testing.T) {
	bin, env := privateCLI(t)
	r := NewRunner(env)
	ctx := context.Background()
	out, e := r.Run(ctx, bin, []string{"env"}, [][2]string{{"AWS_REGION", "eu-west-1"}, {"AWS_PAGER", ""}}, time.Second, nil)
	if e != nil || out.Stdout != "unset|eu-west-1||"+strings.TrimPrefix(env[1], "HOME=") {
		t.Fatalf("source env %q %v", out.Stdout, e)
	}
	out, e = r.Run(ctx, bin, []string{"argv", "literal ; $(touch should-not-run)", "two words"}, nil, time.Second, nil)
	if e != nil || out.Stdout != "literal ; $(touch should-not-run)\ntwo words\n" {
		t.Fatalf("argv %q %v", out.Stdout, e)
	}
	out, e = r.Run(ctx, bin, []string{"stdin"}, nil, time.Second, []byte("private input\x00bytes"))
	if e != nil || out.Stdout != "private input\x00bytes" {
		t.Fatalf("stdin %q %v", out.Stdout, e)
	}
	value, e := r.RunJSON(ctx, bin, []string{"json"}, nil, time.Second)
	if e != nil || value.(map[string]any)["n"] != json.Number("9007199254740993") {
		t.Fatalf("JSON number %#v %v", value, e)
	}
	if value, e := ParseStdout(" \n"); e != nil || value != nil {
		t.Fatal(value, e)
	}
	if _, e := ParseStdout("not json"); e == nil {
		t.Fatal("invalid JSON accepted")
	}
	if _, e := r.Run(ctx, "/definitely-not-a-real-aws", nil, nil, time.Second, nil); e == nil || !strings.Contains(e.Error(), "not installed") {
		t.Fatal(e)
	}
}

func TestCLICapAndSourceLaneReservation(t *testing.T) {
	bin, env := privateCLI(t)
	r := NewRunner(env)
	var wg sync.WaitGroup
	errs := make(chan error, 20)
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, e := r.Run(context.Background(), bin, []string{"peak", "0.15"}, nil, 3*time.Second, nil)
			errs <- e
		}()
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		if e != nil {
			t.Fatal(e)
		}
	}
	raw, e := os.ReadFile(filepath.Join(filepath.Dir(bin), "peaks"))
	if e != nil {
		t.Fatal(e)
	}
	for _, line := range strings.Fields(string(raw)) {
		var n int
		if _, e := fmt.Sscan(line, &n); e != nil || n > 10 {
			t.Fatalf("private child peak %q", line)
		}
	}
	s := r.Stats()
	if s.SpawnedTotal != 20 || s.Running != 0 || s.MaxConcurrent != 10 || s.BackgroundMax != 6 || s.CallMSP95 < s.CallMSP50 {
		t.Fatalf("source stats %+v", s)
	}
	for range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, e := r.Run(WithLane(context.Background(), Background), bin, []string{"sleep", "0.6"}, nil, 3*time.Second, nil)
			if e != nil {
				t.Error(e)
			}
		}()
	}
	deadline := time.Now().Add(time.Second)
	for r.Stats().Running != 6 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	started := time.Now()
	if _, e := r.Run(context.Background(), bin, []string{"sleep", "0"}, nil, time.Second, nil); e != nil {
		t.Fatal(e)
	}
	if time.Since(started) > 500*time.Millisecond {
		t.Fatal("background probes blocked interactive click")
	}
	wg.Wait()
	if r.Stats().WaitMSP95 < 300 {
		t.Fatalf("queued source wait missing %+v", r.Stats())
	}
}

func TestCLITimeoutIncludesQueueAndStreamsBypassSlots(t *testing.T) {
	bin, env := privateCLI(t)
	r := NewRunner(env)
	var wg sync.WaitGroup
	for range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, e := r.Run(WithLane(context.Background(), Background), bin, []string{"sleep", "1.2"}, nil, 3*time.Second, nil)
			if e != nil {
				t.Error(e)
			}
		}()
	}
	deadline := time.Now().Add(time.Second)
	for r.Stats().Running != 6 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	_, e := r.Run(WithLane(context.Background(), Background), bin, []string{"sleep", "1.2"}, nil, 100*time.Millisecond, nil)
	if e == nil || !strings.Contains(e.Error(), "waiting for a free CLI slot") {
		t.Fatalf("queue timeout %v", e)
	}
	before := r.Stats().Running
	done := make(chan error, 1)
	go func() {
		_, e := r.Run(WithLane(context.Background(), Stream), bin, []string{"sleep", "0.3"}, nil, time.Second, nil)
		done <- e
	}()
	time.Sleep(50 * time.Millisecond)
	if r.Stats().Running != before {
		t.Fatal("stream consumed an interactive/background slot")
	}
	if e := <-done; e != nil {
		t.Fatal(e)
	}
	wg.Wait()
	_, e = r.Run(context.Background(), bin, []string{"sleep", "2"}, nil, 30*time.Millisecond, nil)
	if e == nil || !strings.Contains(e.Error(), "aws timed out after") {
		t.Fatal("child timeout not mapped", e)
	}
}
func TestSourceCLIUsesPrivateChildPATHAndRustLossyUTF8(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "otto-aws-private-path-fixture")
	if e := os.WriteFile(bin, []byte("#!/bin/sh\nprintf '\\377\\377'\n"), 0700); e != nil {
		t.Fatal(e)
	}
	r := NewRunner([]string{"PATH=" + dir, "HOME=" + dir})
	out, e := r.RunRaw(context.Background(), filepath.Base(bin), nil, nil, DefaultTimeout, nil)
	if e != nil {
		t.Fatal("private child PATH ignored", e)
	}
	if out.Stdout != "��" {
		t.Fatalf("lossy source grouping %q", out.Stdout)
	}
}
