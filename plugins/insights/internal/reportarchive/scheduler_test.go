package reportarchive

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

var scheduleTestKeys = []string{"daily:20261130_20261130", "weekly:20261123_20261129", "monthly:20261001_20261031"}

func TestScheduleAdmissionReadsItsOwnOrderedArchiveFacts(t *testing.T) {
	root := t.TempDir()
	write := func(name, value string) {
		t.Helper()
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("index.json", `{"series":[{"period_key":"daily:20261130_20261130"}]}`)
	write("daily/report-daily-20261130_20261130.html", "old HTML without a summary or metrics")
	write("weekly/completion-weekly-20261123_20261129.json", `{"complete":false,"attempt":3}`)
	write("monthly/completion-monthly-20261001_20261031.json", `{"complete":true,"no_activity":true}`)
	check := func(want []ScheduleAdmission) {
		t.Helper()
		got, err := new(Archive).ScheduleAdmission(root, scheduleTestKeys)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("scheduler facts = %#v, %v; want %#v", got, err, want)
		}
	}
	want := []ScheduleAdmission{
		{Key: scheduleTestKeys[0], Complete: true, CatchupAllowed: true},
		{Key: scheduleTestKeys[1]},
		{Key: scheduleTestKeys[2], NoActivity: true},
	}
	check(want)

	// A malformed, present manifest prevents a legacy completion; an old
	// string-valued counter does not count as an exhausted attempt.
	write("daily/completion-daily-20261130_20261130.json", "{")
	write("weekly/completion-weekly-20261123_20261129.json", `{"complete":false,"attempt":"3"}`)
	write("monthly/completion-monthly-20261001_20261031.json", `{"complete":false,"stopped":true}`)
	want[0].Complete = false
	want[1].CatchupAllowed = true
	want[2].NoActivity = false
	check(want)

	write("daily/completion-daily-20261130_20261130.json", `{"complete":true}`)
	write("daily/summary-daily-20261130_20261130.md", "summary")
	write("daily/metrics-daily-20261130_20261130.json", "{}")
	want[0].Complete = true
	check(want)
}

func TestScheduleAdmissionChecksBoundsBeforeReading(t *testing.T) {
	root := t.TempDir()
	for _, keys := range [][]string{
		nil,
		append(append([]string{}, scheduleTestKeys...), scheduleTestKeys[0]),
		{scheduleTestKeys[1], scheduleTestKeys[0], scheduleTestKeys[2]},
		{scheduleTestKeys[0], scheduleTestKeys[1], "monthly:20261001_20261031/anything"},
	} {
		if _, err := new(Archive).ScheduleAdmission(root, keys); err == nil {
			t.Fatalf("accepted invalid cadence order or range: %v", keys)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "index.json"), []byte(strings.Repeat(" ", 4*1024*1024+1)), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := new(Archive).ScheduleAdmission(root, scheduleTestKeys); err == nil {
		t.Fatal("an oversized index must fall back")
	}
}
