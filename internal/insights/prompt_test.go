package insights

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestSourcePinnedCollectorPreservesLegacySkillAndConcurrentMaterialization(t *testing.T) {
	root := t.TempDir()
	installed := filepath.Join(root, "library/skills/insights")
	put(t, filepath.Join(installed, "SKILL.md"), "version: 2\nCustom narrative")
	put(t, filepath.Join(installed, "scripts/collect_insights.py"), "# legacy custom collector")
	dir := filepath.Join(root, "insights")
	paths := make([]string, 4)
	var wg sync.WaitGroup
	for i := range paths {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			var e error
			paths[i], e = materializeCollector(dir)
			if e != nil {
				t.Error(e)
			}
		}(i)
	}
	wg.Wait()
	for _, p := range paths {
		if p != paths[0] {
			t.Fatal(paths)
		}
	}
	b, e := os.ReadFile(paths[0])
	if e != nil || !strings.Contains(string(b), "--as-of") {
		t.Fatal(e)
	}
	for _, tc := range []struct{ p, w string }{{"scripts/collect_insights.py", "# legacy custom collector"}, {"SKILL.md", "version: 2\nCustom narrative"}} {
		b, e := os.ReadFile(filepath.Join(installed, tc.p))
		if e != nil || string(b) != tc.w {
			t.Fatal(e, string(b))
		}
	}
	prompt := BuildRunPrompt(Month, 1, date(2026, 9, 30), paths[0], Scheduled)
	if !strings.Contains(prompt, "--period month --offset 1 --as-of 2026-09-30") || !strings.Contains(prompt, paths[0]) {
		t.Fatal(prompt)
	}
	put(t, paths[0], "modified")
	if _, e := materializeCollector(dir); e == nil {
		t.Fatal("modified collector overwritten")
	}
	b, _ = os.ReadFile(paths[0])
	if string(b) != "modified" {
		t.Fatal(string(b))
	}
}
func TestSourceManualRegenerationOverridesExistingWhileSchedulerKeepsIdempotency(t *testing.T) {
	d := date(2026, 9, 30)
	p := "/tmp/synthetic/collector.py"
	manual := BuildRunPrompt(Day, 1, d, p, Manual)
	scheduled := BuildRunPrompt(Day, 1, d, p, Scheduled)
	if !strings.Contains(manual, "--as-of 2026-09-30 --force") || !strings.Contains(manual, "replace this period's report even if it already exists") || strings.Contains(manual, "note that and stop") || strings.Contains(scheduled, "--force") || !strings.Contains(scheduled, "If the period was already generated, note that and stop") {
		t.Fatal(manual, scheduled)
	}
}
