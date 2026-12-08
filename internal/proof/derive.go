package proof

import (
	"encoding/json"
	"otto/internal/orderedjson"
	"strconv"
	"strings"
)

var testNeedles = []string{"cargo test", "cargo nextest", "go test", "npm test", "npm run test", "npm run check", "yarn test", "pnpm test", "jest", "vitest", "playwright test", "pytest", "python -m pytest", "go vet", "cargo clippy", "svelte-check", "ctest", "gradle test", "mvn test", "rspec", "phpunit"}

func LooksLikeTestCommand(command string) bool {
	command = sourceLower(command)
	for _, needle := range testNeedles {
		if strings.Contains(command, needle) {
			return true
		}
	}
	return false
}
func IsTestArtifact(a Artifact) bool {
	return a.Kind == ArtifactCommand && LooksLikeTestCommand(a.Title)
}
func meta(a Artifact, key string) (any, bool) {
	switch m := a.Metadata.(type) {
	case map[string]any:
		v, ok := m[key]
		return v, ok
	case *orderedjson.Object:
		return m.Get(key)
	}
	return nil, false
}
func metaString(a Artifact, key string) (string, bool) {
	v, _ := meta(a, key)
	s, ok := v.(string)
	return s, ok
}
func metaArray(a Artifact, key string) []any {
	v, _ := meta(a, key)
	switch a := v.(type) {
	case []any:
		return a
	case []string:
		r := make([]any, len(a))
		for i, s := range a {
			r[i] = s
		}
		return r
	}
	return nil
}
func metaUint(a Artifact, key string) uint64 {
	v, _ := meta(a, key)
	switch n := v.(type) {
	case json.Number:
		x, _ := strconv.ParseUint(string(n), 10, 64)
		return x
	case uint64:
		return n
	case uint:
		return uint64(n)
	case int:
		if n >= 0 {
			return uint64(n)
		}
	case int64:
		if n >= 0 {
			return uint64(n)
		}
	}
	return 0
}
func IsCurrentPassingTest(a Artifact, arts []Artifact) bool {
	if !IsTestArtifact(a) || a.Status != ArtifactPassed {
		return false
	}
	_, present := meta(a, "proof_identity")
	if a.CreatedBy != "otto" && !present {
		return true
	}
	identities := []any{}
	for _, d := range arts {
		if d.Kind == ArtifactDiff {
			if value, ok := meta(d, "proof_identity"); ok {
				identities = append(identities, value)
			}
		}
	}
	if len(identities) == 0 && !present {
		return true
	}
	id, ok := metaString(a, "proof_identity")
	if !ok || len(identities) == 0 {
		return false
	}
	for _, v := range identities {
		s, ok := v.(string)
		if !ok || s != id {
			return false
		}
	}
	return true
}
func hasKind(arts []Artifact, k ArtifactKind) bool {
	for _, a := range arts {
		if a.Kind == k {
			return true
		}
	}
	return false
}
func anyFailed(arts []Artifact) bool {
	for _, a := range arts {
		if a.Status == ArtifactFailed {
			return true
		}
	}
	return false
}
func passingTest(arts []Artifact) bool {
	for _, a := range arts {
		if IsCurrentPassingTest(a, arts) {
			return true
		}
	}
	return false
}
func DeriveStatus(pack Pack, arts []Artifact) ProofStatus {
	if pack.WaivedBy != nil {
		return StatusWaived
	}
	if len(arts) == 0 {
		return StatusMissing
	}
	if anyFailed(arts) {
		return StatusFailed
	}
	met := false
	switch pack.WorkItemKind {
	case WorkItemSession, WorkItemGoalLoop, WorkItemTask:
		met = hasKind(arts, ArtifactDiff) && passingTest(arts)
	case WorkItemReview:
		met = hasKind(arts, ArtifactReview)
	case WorkItemWorkflowRun:
		met = true
		for _, a := range arts {
			if a.Kind == ArtifactApproval && a.Status != ArtifactPassed {
				met = false
			}
		}
	case WorkItemManual:
		for _, a := range arts {
			if a.Status != ArtifactFailed {
				met = true
			}
		}
	}
	if met {
		return StatusPassed
	}
	return StatusPartial
}
func anyPassed(arts []Artifact, k ArtifactKind) bool {
	for _, a := range arts {
		if a.Kind == k && a.Status == ArtifactPassed {
			return true
		}
	}
	return false
}
func DeriveStatusWithPolicy(p Pack, a []Artifact, c DoneContractPolicy) ProofStatus {
	s := DeriveStatus(p, a)
	if s != StatusPassed {
		return s
	}
	if c.RequireTest && !passingTest(a) || c.RequireCI && !anyPassed(a, ArtifactCI) || c.RequirePRConsistency && !anyPassed(a, ArtifactPrCheck) || c.RequireReview && !anyPassed(a, ArtifactReview) {
		return StatusPartial
	}
	return s
}
func ComputeRisk(arts []Artifact) uint8 {
	risk := 0
	var diff *Artifact
	for i := range arts {
		if arts[i].Kind == ArtifactDiff {
			diff = &arts[i]
			break
		}
	}
	migration := false
	if diff != nil {
		loc := metaUint(*diff, "additions") + metaUint(*diff, "deletions")
		risk += int(min(int32(loc/20), 40))
		files := metaArray(*diff, "risky_files")
		risk += int(min(int32(len(files))*8, 32))
		for _, f := range files {
			if s, ok := f.(string); ok && (strings.Contains(s, "migrations/") || strings.HasSuffix(s, ".sql")) {
				migration = true
			}
		}
	}
	testFound := false
	for _, a := range arts {
		if IsTestArtifact(a) {
			testFound = true
			if a.Status == ArtifactFailed {
				risk += 25
				break
			}
		}
	}
	for _, a := range arts {
		if a.Kind == ArtifactReview && a.Status == ArtifactFailed {
			risk += 15
			break
		}
	}
	if diff != nil && !testFound {
		risk += 10
	}
	if migration {
		risk += 10
	}
	return uint8(min(max(risk, 0), 100))
}
func HasBadge(badges []Badge, b Badge) bool {
	for _, v := range badges {
		if v == b {
			return true
		}
	}
	return false
}
func ComputeBadges(pack Pack, arts []Artifact) []Badge {
	out := []Badge{}
	if pack.Status == StatusWaived {
		out = append(out, BadgeWaived)
	}
	if len(arts) == 0 && pack.Status != StatusWaived {
		out = append(out, BadgeNoProof)
	}
	tests := []Artifact{}
	for _, a := range arts {
		if IsTestArtifact(a) {
			tests = append(tests, a)
		}
	}
	if len(tests) > 0 {
		failed, passed := false, true
		for _, a := range tests {
			failed = failed || a.Status == ArtifactFailed
			passed = passed && IsCurrentPassingTest(a, arts)
		}
		if failed {
			out = append(out, BadgeTestsFailed)
		} else if passed {
			out = append(out, BadgeTestsPassed)
		}
	}
	if anyPassed(arts, ArtifactApproval) {
		out = append(out, BadgeHumanApproved)
	}
	risky := pack.RiskScore >= RiskyThreshold
	for _, a := range arts {
		if a.Kind == ArtifactDiff && len(metaArray(a, "risky_files")) > 0 {
			risky = true
		}
	}
	if risky {
		out = append(out, BadgeRiskyChange)
	}
	if hasKind(arts, ArtifactDiff) && !hasKind(arts, ArtifactCI) {
		out = append(out, BadgeCiMissing)
	}
	ciFailed, ciPending, ciPassed := false, false, false
	for _, a := range arts {
		if a.Kind == ArtifactCI {
			ciFailed = ciFailed || a.Status == ArtifactFailed
			ciPending = ciPending || a.Status == ArtifactPending
			ciPassed = ciPassed || a.Status == ArtifactPassed
		}
	}
	if ciFailed {
		out = append(out, BadgeCiFailed)
	} else if ciPending {
		out = append(out, BadgeCiPending)
	} else if ciPassed {
		out = append(out, BadgeCiPassed)
	}
	for _, a := range arts {
		if (a.Kind == ArtifactDb || a.Kind == ArtifactApi || a.Kind == ArtifactKafka) && a.Status == ArtifactPassed {
			out = append(out, BadgeDbApiVerified)
			break
		}
	}
	for _, a := range arts {
		if a.Kind.IsMedia() && a.Status != ArtifactFailed {
			out = append(out, BadgeUiVerified)
			break
		}
	}
	for _, a := range arts {
		if a.Kind == ArtifactPrCheck && a.Status == ArtifactFailed {
			out = append(out, BadgePrInconsistent)
			break
		}
	}
	for _, a := range arts {
		if a.Kind == ArtifactReview && a.Status == ArtifactFailed {
			out = append(out, BadgeReviewUnresolved)
			break
		}
	}
	return out
}
