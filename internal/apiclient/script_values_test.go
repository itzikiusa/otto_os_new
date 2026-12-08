package apiclient

import (
	"otto/internal/apiclient/scripts"
	"otto/internal/events"
	"otto/internal/sqlast"
	"reflect"
	"testing"
)

func TestSavedBorrowedConcreteScriptAndMatcherIdentity(t *testing.T) {
	r := testRepo(t)
	runner := &scripts.ConfinedRunner{}
	matcher := &sqlast.Client{}
	bus, err := events.NewBus(8)
	if err != nil {
		t.Fatal(err)
	}
	e, err := NewExecutorWithOptions(r, &memorySecrets{values: map[string]string{}}, bus, ExecutorOptions{Scripts: runner, Matcher: matcher})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	if e.scripts != runner || e.matcher != matcher {
		t.Fatal("replaced actual borrowed capabilities")
	}
}

func TestSavedCompleteScriptSnapshotDeletionAndPostErrorRollback(t *testing.T) {
	vars := map[string]any{"unset": "gone", "keep": 12, "null": nil}
	if got := scriptVars(vars); !reflect.DeepEqual(got, map[string]string{"unset": "gone", "keep": "12", "null": ""}) {
		t.Fatal(got)
	}
	applyScriptVars(vars, scripts.Outcome{Vars: map[string]string{"keep": "12"}})
	if !reflect.DeepEqual(vars, map[string]any{"keep": "12"}) {
		t.Fatal(vars)
	}
	failure := "failed"
	applyScriptVars(vars, scripts.Outcome{Error: &failure, Vars: map[string]string{"leak": "bad"}})
	if !reflect.DeepEqual(vars, map[string]any{"keep": "12"}) {
		t.Fatal("failed script changed chain", vars)
	}
}
