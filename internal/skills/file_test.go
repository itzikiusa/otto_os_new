package skills

import (
	"strings"
	"testing"
)

func TestSourceBundledFileReadsCollectorAndRejectsUnsafeComponents(t *testing.T) {
	s, ok := BundledFile("insights", "scripts/collect_insights.py")
	if !ok || !strings.Contains(s, "--as-of") {
		t.Fatal("bundled collector absent")
	}
	for _, p := range []string{"", "../SKILL.md", "/SKILL.md", "scripts//collect_insights.py", "scripts/./collect_insights.py", "scripts\\..\\SKILL.md"} {
		if _, ok := BundledFile("insights", p); ok {
			t.Fatal(p)
		}
	}
}
