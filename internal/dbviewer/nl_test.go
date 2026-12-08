package dbviewer

import (
	"context"
	"errors"
	"otto/internal/core"
	"otto/internal/dbdrivers/model"
	"testing"
)

type scriptedSQLDrafter struct {
	replies  []string
	contexts []DraftContext
	failure  error
}

func (d *scriptedSQLDrafter) Draft(_ context.Context, request DraftContext) (string, error) {
	d.contexts = append(d.contexts, request)
	if d.failure != nil {
		return "", d.failure
	}
	index := len(d.contexts) - 1
	if index >= len(d.replies) {
		return "", nil
	}
	return d.replies[index], nil
}

type scriptedSQLValidator struct {
	calls    []string
	failures int
}

func (v *scriptedSQLValidator) Validate(_ context.Context, sql string) (string, error) {
	v.calls = append(v.calls, sql)
	if len(v.calls) <= v.failures {
		return "", errors.New("fixture engine validation error")
	}
	return "plan", nil
}
func TestNLLoopRejectsWritesFeedsBackAndRequiresActualValidation(t *testing.T) {
	drafter := &scriptedSQLDrafter{replies: []string{"DELETE FROM people", "SELECT 1", "```sql\nSELECT 1\n```"}}
	validator := &scriptedSQLValidator{failures: 1}
	out := mustValue(DriveNLToSQL(context.Background(), loadSourceParser(t), model.Postgres, "question", "summary", drafter, validator, 3))
	if out.SQL != "SELECT 1" || out.Attempts != 3 || out.Plan != "plan" || len(out.Warnings) != 1 || len(validator.calls) != 2 {
		t.Fatal(out, validator.calls)
	}
	if drafter.contexts[1].Prior == nil || drafter.contexts[1].Prior.SQL != "DELETE FROM people" || drafter.contexts[2].Prior.Error != "fixture engine validation error" || drafter.contexts[2].SchemaSummary != "summary" {
		t.Fatal(drafter.contexts)
	}
}
func TestNLLoopClampsAttemptsAndPropagatesDrafterError(t *testing.T) {
	d := &scriptedSQLDrafter{}
	v := &scriptedSQLValidator{}
	_, e := DriveNLToSQL(context.Background(), loadSourceParser(t), model.Postgres, "question", "", d, v, 99)
	assertErrorKind(t, e, core.Invalid, "after 4 attempts")
	if len(d.contexts) != 4 || len(v.calls) != 0 {
		t.Fatal(d.contexts, v.calls)
	}
	failure := errors.New("fixture drafting failure")
	d = &scriptedSQLDrafter{failure: failure}
	_, e = DriveNLToSQL(context.Background(), loadSourceParser(t), model.Postgres, "question", "", d, v, 0)
	if e != failure || len(d.contexts) != 1 {
		t.Fatal(e, d.contexts)
	}
}
func TestExtractSQLSourceFences(t *testing.T) {
	for _, tc := range []struct{ raw, want string }{{" SELECT 1 ", "SELECT 1"}, {"Here:\n```sql\nSELECT 1\n```\nprose", "SELECT 1"}, {"```\nSELECT 2\n```", "SELECT 2"}, {"```SELECT 3", "SELECT 3"}, {"```sql\nSELECT 4", "SELECT 4"}} {
		if got := ExtractSQL(tc.raw); got != tc.want {
			t.Fatal(got, tc.want)
		}
	}
}
