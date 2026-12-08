package telemetrycollector

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"otto/internal/serdejson"
	"otto/internal/telemetry"
	"path/filepath"
	"sort"
	"time"
)

const persistedLimit = 2 * 1024 * 1024

type persistedState struct {
	ScheduleStartedAt *int64                   `json:"schedule_started_at"`
	LatestProfile     *telemetry.NativeProfile `json:"latest_profile"`
	DismissedIDs      []string                 `json:"dismissed_ids"`
	LastAnalysisAt    *int64                   `json:"last_analysis_at"`
	Suggestions       []telemetry.Suggestion   `json:"suggestions"`
}

func defaultPersisted() persistedState {
	return persistedState{DismissedIDs: []string{}, Suggestions: []telemetry.Suggestion{}}
}

// Persisted is a derived source struct, not serde_json::Value. Unknown fields
// use the shared IgnoredAny visitor (including skipped overflow/surrogates),
// while known fields retain typed integer/string/DTO validation and sequences.
var persistedSchema = serdejson.Schema{Name: "Persisted", Fields: []serdejson.Field{
	{Name: "schedule_started_at", Kind: serdejson.Int64, Nullable: true, Default: true},
	{Name: "latest_profile", Kind: serdejson.IgnoredAny, Nullable: true, Default: true, Validate: func(raw json.RawMessage) error { var v telemetry.NativeProfile; return json.Unmarshal(raw, &v) }},
	{Name: "dismissed_ids", Kind: serdejson.Array, Element: &serdejson.Field{Kind: serdejson.String}, Default: true},
	{Name: "last_analysis_at", Kind: serdejson.Int64, Nullable: true},
	{Name: "suggestions", Kind: serdejson.Array, Element: &serdejson.Field{Kind: serdejson.IgnoredAny, Validate: func(raw json.RawMessage) error { var v telemetry.Suggestion; return json.Unmarshal(raw, &v) }}, Required: true},
}}

func decodePersisted(raw []byte) persistedState {
	empty := defaultPersisted()
	if len(raw) > persistedLimit {
		return empty
	}
	fields, parseErr := serdejson.Parse(raw, persistedSchema)
	if parseErr != nil {
		return empty
	}
	// Materialize only visited known fields. Nested DTO UnmarshalJSON methods
	// themselves use their source typed schemas; skipped unknown values never
	// become Value and must not be normalized by a preliminary ParseValue.
	selected, err := json.Marshal(fields)
	if err != nil {
		return empty
	}
	out := defaultPersisted()
	if json.Unmarshal(selected, &out) != nil {
		return empty
	}
	seen := map[string]bool{}
	ids := []string{}
	for _, id := range out.DismissedIDs {
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	out.DismissedIDs = ids
	return out
}
func loadPersisted(dir string) persistedState {
	f, err := openOwnedFile(filepath.Join(dir, "analysis.json"), os.O_RDONLY, 0600)
	if err != nil {
		return defaultPersisted()
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, persistedLimit+1))
	if err != nil {
		return defaultPersisted()
	}
	return decodePersisted(raw)
}
func (s *Service) savePersisted() error {
	s.mu.Lock()
	raw, err := json.Marshal(s.persisted)
	s.mu.Unlock()
	if err != nil {
		return err
	}
	if err = os.MkdirAll(s.dir, 0700); err != nil {
		return err
	}
	info, err := os.Lstat(s.dir)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("telemetry state directory is not owned regular directory")
	}
	if err = os.Chmod(s.dir, 0700); err != nil {
		return err
	}
	pending := filepath.Join(s.dir, "analysis.pending.json")
	f, err := openOwnedFile(pending, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0600)
	if err != nil {
		return err
	}
	_, writeErr := f.Write(raw)
	modeErr := f.Chmod(0600)
	closeErr := f.Close()
	if err = errors.Join(writeErr, modeErr, closeErr); err != nil {
		return err
	}
	return os.Rename(pending, filepath.Join(s.dir, "analysis.json"))
}

// Caller holds s.mu. Source first deadline is persisted enable time, never
// process start or last request. The fallback matters only for absent state.
func (s *Service) nextAnalysisAt(c telemetry.Config, now int64) int64 {
	interval := int64(c.AnalysisIntervalHours) * 3600
	if s.persisted.LastAnalysisAt != nil {
		return *s.persisted.LastAnalysisAt + interval
	}
	base := now
	if s.persisted.ScheduleStartedAt != nil {
		base = *s.persisted.ScheduleStartedAt
	}
	return base + min(int64(3600), interval)
}
func (s *Service) ensureSchedule() error {
	s.analysisMu.Lock()
	defer s.analysisMu.Unlock()
	s.mu.Lock()
	missing := s.persisted.ScheduleStartedAt == nil
	if missing {
		now := time.Now().Unix()
		s.persisted.ScheduleStartedAt = &now
	}
	s.mu.Unlock()
	if missing {
		return s.savePersisted()
	}
	return nil
}
