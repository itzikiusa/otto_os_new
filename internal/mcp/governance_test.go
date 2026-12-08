package mcp

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"
)

type scriptedStages struct {
	policy     PolicyEffect
	gate       ApprovalGate
	rule       bool
	stop       string
	auditFails bool
	ran        []string
	failAt     string
}

func (s *scriptedStages) step(name string) error {
	s.ran = append(s.ran, name)
	if s.failAt == name {
		return errors.New("stage failed")
	}
	return nil
}
func (s *scriptedStages) Policy(context.Context) (PolicyEffect, error) {
	return s.policy, s.step("policy")
}
func (s *scriptedStages) Deny(_ context.Context, reason string) (string, error) {
	return "denied: " + reason, s.step("deny:" + reason)
}
func (s *scriptedStages) ApprovalGate(_ context.Context, requires bool) ApprovalGate {
	s.step(fmt.Sprintf("gate:%v", requires))
	g := s.gate
	g.Needed = g.Needed || requires
	return g
}
func (s *scriptedStages) AutoApprove(context.Context) bool { s.step("auto"); return s.rule }
func (s *scriptedStages) Approval(context.Context) (Approval[string], error) {
	return Approval[string]{Granted: s.stop == "", Outcome: s.stop}, s.step("approval")
}
func (s *scriptedStages) DryRun(context.Context) (string, error) { return "dry_run", s.step("dry_run") }
func (s *scriptedStages) Audit(_ context.Context, d Decision) (string, error) {
	err := s.step("audit:" + string(d))
	if s.auditFails {
		err = errors.New("audit insert failed")
	}
	return "row", err
}

// Source governance.rs::the_stage_table_for_both_entry_points, all15 rows.
func TestGovernanceSourceStageTable(t *testing.T) {
	danger := ApprovalGate{Needed: true, AutoApprovable: true}
	tests := []struct {
		name string
		set  StageSet
		fake scriptedStages
		dry  bool
		want string
		ran  []string
	}{
		{"server policy deny", RegisteredServers, scriptedStages{policy: PolicyEffect{Kind: "deny", Reason: "no prod"}}, false, "denied: policy denied: no prod", []string{"policy", "deny:policy denied: no prod"}},
		{"otto never policy", OttoTools, scriptedStages{policy: PolicyEffect{Kind: "deny"}}, false, "exec:allowed:row", []string{"gate:false", "audit:allowed"}},
		{"server policy dryrun", RegisteredServers, scriptedStages{policy: PolicyEffect{Kind: "require_dry_run"}}, false, "dry_run", []string{"policy", "gate:false", "dry_run"}},
		{"server policy approval", RegisteredServers, scriptedStages{policy: PolicyEffect{Kind: "require_approval"}}, false, "exec:approved:row", []string{"policy", "gate:true", "approval", "audit:approved"}},
		{"server allow", RegisteredServers, scriptedStages{}, false, "exec:allowed:row", []string{"policy", "gate:false", "audit:allowed"}},
		{"otto rule", OttoTools, scriptedStages{gate: danger, rule: true}, false, "exec:auto_approved:row", []string{"gate:false", "auto", "audit:auto_approved"}},
		{"otto no rule", OttoTools, scriptedStages{gate: danger}, false, "exec:approved:row", []string{"gate:false", "auto", "approval", "audit:approved"}},
		{"server never auto", RegisteredServers, scriptedStages{gate: danger, rule: true}, false, "exec:approved:row", []string{"policy", "gate:false", "approval", "audit:approved"}},
		{"otto forced", OttoTools, scriptedStages{gate: ApprovalGate{Needed: true}, rule: true}, false, "exec:approved:row", []string{"gate:false", "approval", "audit:approved"}},
		{"otto pending", OttoTools, scriptedStages{gate: danger, stop: "pending"}, false, "pending", []string{"gate:false", "auto", "approval"}},
		{"otto read", OttoTools, scriptedStages{}, false, "exec:allowed:row", []string{"gate:false", "audit:allowed"}},
		{"otto explicit dryrun", OttoTools, scriptedStages{gate: danger}, true, "dry_run", []string{"gate:false", "auto", "dry_run"}},
		{"server explicit dryrun", RegisteredServers, scriptedStages{gate: danger}, true, "dry_run", []string{"policy", "gate:false", "dry_run"}},
		{"server failed audit", RegisteredServers, scriptedStages{auditFails: true}, false, "err:audit insert failed", []string{"policy", "gate:false", "audit:allowed"}},
		{"otto failed audit", OttoTools, scriptedStages{auditFails: true}, false, "err:audit insert failed", []string{"gate:false", "audit:allowed"}},
		{"policy dryrun still approval", RegisteredServers, scriptedStages{policy: PolicyEffect{Kind: "require_dry_run"}, gate: danger}, false, "dry_run", []string{"policy", "gate:false", "approval", "dry_run"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := RunGovernance[string, string](context.Background(), tc.set, &tc.fake, tc.dry)
			out := got.Outcome
			if err != nil {
				out = "err:" + err.Error()
			} else if got.Execute {
				out = "exec:" + string(got.Decision) + ":" + got.Row
			}
			if out != tc.want || !reflect.DeepEqual(tc.fake.ran, tc.ran) {
				t.Fatalf("out=%q stages=%v want=%q %v", out, tc.fake.ran, tc.want, tc.ran)
			}
		})
	}
}
func TestGovernanceStageFailureStopsBeforeExecution(t *testing.T) {
	for _, tc := range []struct {
		stage  string
		policy PolicyEffect
		gate   ApprovalGate
		dry    bool
	}{{stage: "policy"}, {stage: "deny:policy denied: source", policy: PolicyEffect{Kind: "deny", Reason: "source"}}, {stage: "approval", gate: ApprovalGate{Needed: true}}, {stage: "dry_run", dry: true}, {stage: "audit:allowed"}} {
		s := &scriptedStages{policy: tc.policy, gate: tc.gate, failAt: tc.stage}
		got, err := RunGovernance[string, string](context.Background(), RegisteredServers, s, tc.dry)
		if err == nil || got.Execute || s.ran[len(s.ran)-1] != tc.stage {
			t.Fatalf("failed stage %s result=%+v err=%v stages=%v", tc.stage, got, err, s.ran)
		}
	}
}
