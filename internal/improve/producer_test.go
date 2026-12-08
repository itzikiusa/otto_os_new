//go:build darwin || linux

package improve

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestSourceHeadlessProviderInvocation(t *testing.T) {
	t.Parallel()
	for _, v := range []struct {
		provider, program string
		args              []string
		flag              *string
	}{{"codex", "codex", []string{"exec", "--dangerously-bypass-approvals-and-sandbox", "--skip-git-repo-check"}, nil}, {"agy", "agy", []string{"--dangerously-skip-permissions"}, ptr("--print")}, {"custom-provider", "custom-provider", []string{"-p", "--dangerously-skip-permissions"}, nil}} {
		program, args, flag := headlessExec(v.provider)
		if program != v.program || !reflect.DeepEqual(args, v.args) || (flag == nil) != (v.flag == nil) || flag != nil && *flag != *v.flag {
			t.Fatal("source provider invocation drift", v.provider, program, args, flag)
		}
	}
}
func ptr(s string) *string { return &s }
func TestSourceRealProducerOnlyRetriesInvalidJSONOnce(t *testing.T) {
	t.Parallel()
	if _, err := NewRealProposalProducer(nil); err == nil {
		t.Fatal("missing actual orchestrator accepted")
	}
	var prompts []string
	p := &RealProposalProducer{run: func(_ context.Context, prompt, cwd, provider string) (string, error) {
		prompts = append(prompts, prompt)
		if cwd != "/private/fixture" || provider != "codex" {
			t.Fatal("source invocation inputs changed")
		}
		if len(prompts) == 1 {
			return "not JSON", nil
		}
		return `{"run_summary":"ok"}`, nil
	}}
	got, err := p.Produce(context.Background(), "PROMPT", "/private/fixture", "codex")
	if err != nil || got.RunSummary != "ok" || len(prompts) != 2 || prompts[1] != "PROMPT\n\nIMPORTANT: your previous reply was not valid JSON. Reply with ONLY the JSON object, no prose, no markdown fence." {
		t.Fatal(got, err, prompts)
	}
	calls := 0
	p.run = func(context.Context, string, string, string) (string, error) {
		calls++
		return "", errors.New("synthetic execution failed")
	}
	if _, err = p.Produce(context.Background(), "P", "C", "V"); err == nil || calls != 1 {
		t.Fatal("runtime failure must not trigger parse retry", err, calls)
	}
	calls = 0
	p.run = func(context.Context, string, string, string) (string, error) { calls++; return "invalid", nil }
	_, err = p.Produce(context.Background(), "P", "C", "V")
	if err == nil || calls != 2 || !strings.Contains(err.Error(), "analysis agent (V) returned no valid proposal: invalid: no JSON object in proposal") {
		t.Fatal("second parse failure source detail", err, calls)
	}
}
