package sessionsrepo

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"otto/internal/chronotime"
	"otto/internal/core"
)

func TestPersistedSessionLeapRowsRemainDistinctAndSerializeAutoSi(t *testing.T) {
	r, store := setup(t)
	ctx := context.Background()
	s := create(t, r, input())
	execute(t, store, "UPDATE sessions SET created_at=?,last_active_at=? WHERE id=?", "2016-12-31T23:59:60.12+00:00", "2017-01-01T01:59:60.00012+02:00", s.ID)
	got, e := r.Get(ctx, s.ID)
	if e != nil {
		t.Fatal(e)
	}
	for _, test := range []struct {
		value any
		want  string
	}{{got.CreatedAt, `"2016-12-31T23:59:60.120Z"`}, {got.LastActiveAt, `"2016-12-31T23:59:60.000120Z"`}} {
		raw, e := json.Marshal(test.value)
		if e != nil || string(raw) != test.want {
			t.Fatalf("persisted Chrono identity %s error%v want%s", raw, e, test.want)
		}
	}
	if got.CreatedAt.Equal(got.LastActiveAt) {
		t.Fatal("different leap fractions collapsed")
	}
	rows, e := r.ListByWorkspace(ctx, "w1")
	if e != nil || len(rows) != 1 || !rows[0].CreatedAt.Equal(got.CreatedAt) {
		t.Fatalf("list lost timestamp identity %+v %v", rows, e)
	}
}

func TestPersistedSessionExtendedYearsRetainStrictSourceSQLRejection(t *testing.T) {
	for _, field := range []string{"created_at", "last_active_at"} {
		t.Run(field, func(t *testing.T) {
			r, store := setup(t)
			s := create(t, r, input())
			value := "+10000-01-02T03:04:05+00:00"
			execute(t, store, "UPDATE sessions SET "+field+"=? WHERE id=?", value, s.ID)
			_, e := r.Get(context.Background(), s.ID)
			var typed core.Error
			if !errors.As(e, &typed) || typed.Kind != core.Internal || !strings.Contains(e.Error(), "bad timestamp '"+value+"'") {
				t.Fatalf("strict source SQL error %v", e)
			}
		})
	}
}

func TestSessionStorageTimeRetainsChronoAutoSiLeapAndExtendedFormatting(t *testing.T) {
	for _, test := range []struct{ input, want string }{
		{`"2026-01-02T03:04:05.12Z"`, "2026-01-02T03:04:05.120+00:00"},
		{`"2016-12-31T23:59:60.00012Z"`, "2016-12-31T23:59:60.000120+00:00"},
		{`"+10000-01-02T03:04:05Z"`, "+10000-01-02T03:04:05+00:00"},
	} {
		var timestamp chronotime.Time
		if e := json.Unmarshal([]byte(test.input), &timestamp); e != nil {
			t.Fatal(e)
		}
		if got := storageTime(timestamp); got != test.want {
			t.Fatalf("storage got%q want%q", got, test.want)
		}
	}
}

func TestAutoArchiveCutoffBindsLeapIdentityWithoutNormalization(t *testing.T) {
	r, store := setup(t)
	ctx := context.Background()
	var expected []string
	for i, stamp := range []string{"2016-12-31T23:59:59.900+00:00", "2016-12-31T23:59:60.400+00:00", "2017-01-01T00:00:00.100+00:00"} {
		s := create(t, r, input())
		execute(t, store, "UPDATE sessions SET last_active_at=? WHERE id=?", stamp, s.ID)
		if i < 2 {
			expected = append(expected, s.ID)
		}
	}
	cutoff, e := chronotime.ParseRFC3339("2016-12-31T23:59:60.5Z")
	if e != nil {
		t.Fatal(e)
	}
	got, e := r.AutoArchiveCandidateIDs(ctx, cutoff, "", 256)
	if e != nil || !reflect.DeepEqual(sorted(got), sorted(expected)) {
		t.Fatalf("leap cutoff candidates got%v want%v err%v", got, expected, e)
	}
}
