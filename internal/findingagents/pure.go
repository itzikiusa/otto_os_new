// Package findingagents owns the source agent-backed finding workflows.
package findingagents

import (
	"fmt"
	"os"
	"otto/internal/findingmodel"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

type TestPlan struct {
	Manifest string
	Args     []string
}

func CargoTestPlan(worktree, test string) (TestPlan, bool) {
	file, filter := test, ""
	if i := strings.Index(test, ".rs::"); i >= 0 && strings.TrimSpace(test[i+5:]) != "" {
		file = test[:i] + ".rs"
		parts := strings.Split(test[i+5:], "::")
		filter = parts[len(parts)-1]
	}
	if !strings.HasSuffix(file, ".rs") {
		if strings.ContainsAny(file, "/.") {
			return TestPlan{}, false
		}
		parts := strings.Split(file, "::")
		return TestPlan{Args: []string{parts[len(parts)-1]}}, true
	}
	stem := filepath.Base(file)
	if i := strings.LastIndex(stem, "."); i > 0 {
		stem = stem[:i]
	}
	pkg := ""
	cur, valid := sourceParent(file)
	for valid {
		if info, e := os.Stat(sourceJoin(sourceJoin(worktree, cur), "Cargo.toml")); e == nil && info.Mode().IsRegular() {
			pkg = cur
			break
		}
		cur, valid = sourceParent(cur)
	}
	plan := TestPlan{}
	if pkg != "" {
		plan.Manifest = sourceJoin(pkg, "Cargo.toml")
	}
	parent, _ := sourceParent(file)
	if sourcePathEqual(parent, sourceJoin(pkg, "tests")) {
		plan.Args = []string{"--test", stem}
		if filter != "" {
			plan.Args = append(plan.Args, filter)
		}
	} else {
		if filter != "" {
			stem = filter
		}
		plan.Args = []string{stem}
	}
	return plan, true
}

// Rust Path joins retain kernel-significant dot-dot and symlink components;
// absolute child paths replace the base. filepath.Join would clean them.
func sourceJoin(base, child string) string {
	if strings.HasPrefix(child, "/") {
		return child
	}
	if base == "" {
		return child
	}
	if child == "" {
		return base
	}
	return strings.TrimRight(base, "/") + "/" + child
}
func sourceParent(path string) (string, bool) {
	path = strings.TrimRight(path, "/")
	if path == "" {
		return "", false
	}
	i := strings.LastIndex(path, "/")
	if i < 0 {
		return "", true
	}
	if i == 0 {
		return "/", true
	}
	return strings.TrimRight(path[:i], "/"), true
}
func sourcePathEqual(a, b string) bool {
	components := func(p string) string {
		out := []string{}
		if strings.HasPrefix(p, "/") {
			out = append(out, "")
		}
		for _, part := range strings.Split(p, "/") {
			if part != "" && part != "." {
				out = append(out, part)
			}
		}
		return strings.Join(out, "/")
	}
	return components(a) == components(b)
}

func CargoTestsPassed(output string) uint64 {
	var total uint64
	for _, line := range strings.Split(output, "\n") {
		rest, ok := strings.CutPrefix(strings.TrimSpace(line), "test result: ")
		if !ok {
			continue
		}
		i := strings.Index(rest, " passed")
		if i < 0 {
			continue
		}
		prefix := rest[:i]
		start := len(prefix)
		for start > 0 && prefix[start-1] >= '0' && prefix[start-1] <= '9' {
			start--
		}
		n, e := strconv.ParseUint(prefix[start:], 10, 64)
		if e == nil {
			total += n
		}
	}
	return total
}
func IsTestPath(path string) bool {
	lower := strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' {
			return r + ('a' - 'A')
		}
		return r
	}, path)
	code := false
	for _, ext := range []string{".rs", ".ts", ".tsx", ".js", ".py", ".go", ".java"} {
		code = code || strings.HasSuffix(lower, ext)
	}
	return code && (strings.Contains(lower, "test") || strings.Contains(lower, "spec") || strings.Contains(lower, "__tests__"))
}
func NewTest(before, now []string) *string {
	seen := map[string]bool{}
	for _, p := range before {
		seen[p] = true
	}
	var added []string
	for _, p := range now {
		if !seen[p] {
			added = append(added, p)
		}
	}
	if len(added) == 0 {
		return nil
	}
	sort.Strings(added)
	return &added[0]
}
func StampFix(before, now *string) *string {
	if now == nil || before != nil && *before == *now {
		return nil
	}
	s := *now
	return &s
}
func val(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
func FixPrompt(f findingmodel.Finding) string {
	return fmt.Sprintf("You are fixing a code-review finding in this repository.\n\nTitle: %s\nSeverity: %s\nLocation: %s\n\nEvidence:\n%s\n\nWhy it's a problem: %s\n\nSuggested fix: %s\n\nMake the MINIMAL change that resolves it, then commit it with a clear message. Do not change unrelated code.", f.Title, f.Severity, val(f.Path), f.Evidence, f.AgentReasoningSummary, val(f.SuggestedFix))
}
func VerifyPrompt(f findingmodel.Finding) string {
	return fmt.Sprintf("Verify whether this code-review finding is resolved at the current HEAD.\n\nTitle: %s\nLocation: %s\nOriginal evidence:\n%s\n\nInspect the code and state clearly whether the issue is resolved.", f.Title, val(f.Path), f.Evidence)
}
func RegressionPrompt(f findingmodel.Finding) string {
	return fmt.Sprintf("Write a regression test that FAILS on the bug described below and PASSES once it is fixed. Add it to this repo's test suite and commit it.\n\nTitle: %s\nLocation: %s\nEvidence:\n%s\n\nReasoning: %s", f.Title, val(f.Path), f.Evidence, f.AgentReasoningSummary)
}
