package telemetrycollector

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPersistedSourceDefaultsAndWholeValueFallback(t *testing.T) {
	for _, raw := range []string{`{}`, `{"suggestions":null}`, `{"suggestions":[],"last_analysis_at":1.5}`, `{"suggestions":[],"last_analysis_at":9223372036854775808}`, `{"suggestions":[{}]}`, `{"suggestions":[],"latest_profile":{}}`, strings.Repeat(" ", 2*1024*1024+1)} {
		p := decodePersisted([]byte(raw))
		if p.ScheduleStartedAt != nil || p.LastAnalysisAt != nil || p.LatestProfile != nil || len(p.Suggestions) != 0 || len(p.DismissedIDs) != 0 {
			t.Fatalf("invalid state retained: %+v", p)
		}
	}
	p := decodePersisted([]byte(`{"suggestions":[],"schedule_started_at":123,"last_analysis_at":null,"dismissed_ids":["z","a","z"],"unknown":true}`))
	if p.ScheduleStartedAt == nil || *p.ScheduleStartedAt != 123 || p.LastAnalysisAt != nil || len(p.DismissedIDs) != 2 || p.DismissedIDs[0] != "a" {
		t.Fatalf("source state defaults/ordered-set: %+v", p)
	}
	p = decodePersisted([]byte(`{"suggestions":[],"last_analysis_at":17}`))
	if p.LastAnalysisAt == nil || *p.LastAnalysisAt != 17 || p.ScheduleStartedAt != nil {
		t.Fatal(p)
	}
}
func TestPersistedPrivateAtomicSaveAndSourceSchedule(t *testing.T) {
	s := coreService(t)
	n := int64(100)
	s.persisted.ScheduleStartedAt = &n
	if err := s.savePersisted(); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(s.dir)
	if err != nil || info.Mode().Perm() != 0700 {
		t.Fatal(info, err)
	}
	file := filepath.Join(s.dir, "analysis.json")
	info, err = os.Stat(file)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal(info, err)
	}
	if _, err := os.Stat(filepath.Join(s.dir, "analysis.pending.json")); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err = json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	if string(fields["suggestions"]) != "[]" || string(fields["dismissed_ids"]) != "[]" {
		t.Fatal(string(raw))
	}
	cfg := s.Config()
	if got := s.nextAnalysisAt(cfg, 1000); got != 3700 {
		t.Fatal(got)
	}
	last := int64(5000)
	s.persisted.LastAnalysisAt = &last
	if got := s.nextAnalysisAt(cfg, 1000); got != 5000+24*3600 {
		t.Fatal(got)
	}
}
func TestSourceProductionConfigureScheduleSaveFailureBeforeLiveMutation(t *testing.T) {
	s := coreService(t)
	s.managedMode = true
	if err := os.WriteFile(s.dir, []byte("not a directory"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg := s.Config()
	cfg.Enabled = true
	if err := s.Configure(context.Background(), cfg); err == nil {
		t.Fatal("save failure hidden")
	}
	if s.Enabled() || s.Revision() != 1 {
		t.Fatal("live config changed before schedule save", s.Config(), s.Revision())
	}
	// Source mutates the persisted schedule before save; no transactional rollback.
	if s.persisted.ScheduleStartedAt == nil {
		t.Fatal("source in-memory schedule lost")
	}
}
