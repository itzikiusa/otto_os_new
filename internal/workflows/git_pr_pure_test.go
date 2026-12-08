package workflows

import (
	"encoding/json"
	"sort"
	"strings"
	"testing"
)

func targetIDs(values []json.RawMessage) []string {
	ids := []string{}
	for _, v := range values {
		if id, ok := stringSpec(bindingFields(v), "repo_id"); ok {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	return ids
}
func TestSourceCollectPRTargetsSingleReviewReference(t *testing.T) {
	input := json.RawMessage(`{"repo_id":"R1","base":"develop","worktree":"/w/r1","passed":true}`)
	got := CollectPRTargets(json.RawMessage(`{}`), input)
	if ids := strings.Join(targetIDs(got), ","); ids != "R1" {
		t.Fatal(got)
	}
	if base, ok := stringSpec(bindingFields(got[0]), "base"); !ok || base != "develop" {
		t.Fatal(got)
	}
}
func TestSourceCollectPRTargetsFanInMultipleRepos(t *testing.T) {
	got := CollectPRTargets(json.RawMessage(`{}`), json.RawMessage(`{"revA":{"repo_id":"A","base":"main","worktree":"/w/a"},"revB":{"repo_id":"B","base":"release","worktree":"/w/b"}}`))
	if ids := strings.Join(targetIDs(got), ","); ids != "A,B" {
		t.Fatal(ids)
	}
}
func TestSourceCollectPRTargetsLoopReposAndExplicitParams(t *testing.T) {
	got := CollectPRTargets(json.RawMessage(`{"repos":[{"repo_id":"P1","worktree":"/w/p1"}]}`), json.RawMessage(`{"repos":[{"repo_id":"L1","base":"dev","worktree":"/w/l1"}]}`))
	if ids := strings.Join(targetIDs(got), ","); ids != "L1,P1" {
		t.Fatal(ids)
	}
}
func TestSourceCollectPRTargetsEmptyWithOnlyWorkingDirectory(t *testing.T) {
	if got := CollectPRTargets(json.RawMessage(`{}`), json.RawMessage(`{"working_directory":"/w/x","goals":["g"]}`)); len(got) != 0 {
		t.Fatal(got)
	}
}
func TestSourceGitPRRequiresAnOpenedPRWhenAnOpenErrorExists(t *testing.T) {
	prs := []json.RawMessage{json.RawMessage(`{"repo":"checkout","opened":false,"error":"upstream: forge returned 422: no git account for this repo","title":"t","description":"d"}`)}
	e := requireOpened(true, 0, prs)
	if e == nil || !strings.Contains(e.Error(), "asked to open a PR but none opened") || !strings.Contains(e.Error(), "422") {
		t.Fatal(e)
	}
	if e := requireOpened(false, 0, prs); e != nil {
		t.Fatal(e)
	}
	if e := requireOpened(true, 1, prs); e != nil {
		t.Fatal(e)
	}
	if e := requireOpened(true, 0, []json.RawMessage{json.RawMessage(`{"opened":false}`)}); e != nil {
		t.Fatal(e)
	}
}
