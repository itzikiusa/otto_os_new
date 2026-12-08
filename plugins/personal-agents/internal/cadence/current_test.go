package cadence

import (
	"encoding/json"
	"testing"
)

// Frozen Otto's cadence.rs requires one or two ASCII hour digits, a single
// separator and exactly two ASCII minute digits for daily and weekly saves.
func TestCurrentDailyAndWeeklyAtSyntax(t *testing.T) {
	cases := []struct {
		at    string
		valid bool
	}{
		{"09:05", true},
		{"9:05", true},
		{"0:00", true},
		{"23:59", true},
		{"9:5", false},
		{"09:05:00", false},
		{" 9:05", false},
		{"+9:05", false},
		{"09:+5", false},
		{"١:05", false},
		{"24:00", false},
		{"09:60", false},
	}
	for _, cadence := range []string{"daily", "weekly"} {
		for _, test := range cases {
			t.Run(cadence+"/"+test.at, func(t *testing.T) {
				spec, err := json.Marshal(map[string]any{"cadence": cadence, "at": test.at, "weekday": 1})
				if err != nil {
					t.Fatal(err)
				}
				got := Validate(spec)
				if (got == nil) != test.valid {
					t.Fatalf("validate returned %v, want valid %v", got, test.valid)
				}
			})
		}
	}
}
