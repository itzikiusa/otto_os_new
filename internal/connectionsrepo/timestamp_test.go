package connectionsrepo

import (
	"otto/internal/chronotime"
	"testing"
	"time"
)

func TestStorageTimestampUsesChronoAutoSi(t *testing.T) {
	for _, tc := range []struct {
		ns   int
		want string
	}{{0, "2026-01-01T00:00:00+00:00"}, {120000000, "2026-01-01T00:00:00.120+00:00"}, {123400000, "2026-01-01T00:00:00.123400+00:00"}, {123456700, "2026-01-01T00:00:00.123456700+00:00"}} {
		v := time.Date(2026, 1, 1, 0, 0, 0, tc.ns, time.UTC)
		ct, e := chronotime.FromTime(v)
		if e != nil {
			t.Fatal(e)
		}
		got := storageTimestamp(ct)
		if got != tc.want {
			t.Fatalf("got %q want %q; unequal timestamp TEXT breaks recency equality", got, tc.want)
		}
	}
}
