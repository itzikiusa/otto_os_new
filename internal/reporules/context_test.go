package reporules

import (
	"otto/internal/findingmodel"
	"strings"
	"testing"
)

func TestSourceRepoRuleContextRendersEnabledOnly(t *testing.T) {
	cat, sev, glob := " security ", " high ", " *.go "
	rules := []findingmodel.RepoRule{{Title: "  Never build SQL with format!  ", Body: " Use parameterized queries.\r\nSecond line. ", Category: &cat, Severity: &sev, Glob: &glob, Enabled: true}, {Title: "Disabled rule", Body: "should not appear", Enabled: false}}
	got := RenderContextBlock(rules)
	if got != "- **Never build SQL with format!** _(security, high, scope: *.go)_\n  Use parameterized queries.\n  Second line." {
		t.Fatal(got)
	}
	if strings.Contains(got, "Disabled rule") {
		t.Fatal(got)
	}
	if RenderContextBlock(nil) != "" || RenderContextBlock(rules[1:]) != "" {
		t.Fatal("disabled rules rendered")
	}
}
