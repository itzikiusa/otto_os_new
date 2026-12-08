package telemetrycollector

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"otto/internal/telemetry"
	"sort"
	"strconv"
	"time"
)

func rowString(row any, key string) string {
	m, ok := row.(map[string]any)
	if !ok {
		return ""
	}
	v, _ := m[key].(string)
	return v
}
func rowNumber(row any, key string) float64 {
	m, ok := row.(map[string]any)
	if !ok {
		return 0
	}
	var n float64
	switch v := m[key].(type) {
	case float64:
		n = v
	case json.Number:
		n, _ = v.Float64()
	case string:
		n, _ = strconv.ParseFloat(v, 64)
	}
	if math.IsNaN(n) || math.IsInf(n, 0) {
		return 0
	}
	return n
}
func operationsFromRows(rows []any) []telemetry.OperationSummary {
	out := make([]telemetry.OperationSummary, 0, len(rows))
	for _, r := range rows {
		out = append(out, telemetry.OperationSummary{Component: rowString(r, "component"), Name: rowString(r, "name"), Count: floatU64(rowNumber(r, "count")), Errors: floatU64(rowNumber(r, "errors")), P50MS: rowNumber(r, "p50_ms"), P95MS: rowNumber(r, "p95_ms"), MaxMS: rowNumber(r, "max_ms"), TotalMS: rowNumber(r, "total_ms"), TraceID: rowString(r, "trace_id")})
	}
	return out
}

// Suggestions returns an owned snapshot: callers cannot mutate persisted data.
func (s *Service) Suggestions() []telemetry.Suggestion {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []telemetry.Suggestion{}
	for _, v := range s.persisted.Suggestions {
		if !v.Dismissed {
			v.SelfMS = clonePointer(v.SelfMS)
			v.PeakCPUPercent = clonePointer(v.PeakCPUPercent)
			v.PeakRSSMB = clonePointer(v.PeakRSSMB)
			out = append(out, v)
		}
	}
	return out
}
func (s *Service) LatestProfile() *telemetry.NativeProfile {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.persisted.LatestProfile == nil {
		return nil
	}
	v := *s.persisted.LatestProfile
	v.Frames = append([]string{}, v.Frames...)
	return &v
}
func (s *Service) Dismiss(ctx context.Context, id string) error {
	if !s.beginJob() {
		return errors.New("telemetry collector closed")
	}
	defer s.endJob()
	s.analysisMu.Lock()
	defer s.analysisMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	found := sort.SearchStrings(s.persisted.DismissedIDs, id)
	has := found < len(s.persisted.DismissedIDs) && s.persisted.DismissedIDs[found] == id
	if len(s.persisted.DismissedIDs) >= 4096 && !has {
		s.mu.Unlock()
		return errors.New("telemetry dismissal history is full")
	}
	index := -1
	for i, v := range s.persisted.Suggestions {
		if v.ID == id {
			index = i
			break
		}
	}
	if index < 0 {
		s.mu.Unlock()
		return errors.New("recommendation not found")
	}
	s.persisted.Suggestions[index].Dismissed = true
	if !has {
		s.persisted.DismissedIDs = append(s.persisted.DismissedIDs, id)
		sort.Strings(s.persisted.DismissedIDs)
	}
	s.mu.Unlock()
	return s.savePersisted()
}
func (s *Service) Analyze(ctx context.Context) ([]telemetry.Suggestion, error) {
	if !s.beginJob() {
		return nil, errors.New("telemetry collector closed")
	}
	defer s.endJob()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(s.stopContext, cancel)
	defer stop()
	if !s.Enabled() {
		return nil, errors.New("enable telemetry before analyzing")
	}
	s.analysisMu.Lock()
	defer s.analysisMu.Unlock()
	cfg := s.Config()
	now := time.Now().Unix()
	// Deliberately source foreground Engine reads, including scheduled Analyze.
	rows, err := s.engine.QueryRows(ctx, slowOperationsSQL(cfg))
	if err != nil {
		return nil, err
	}
	self := map[operationKey]float64{}
	if rows, err := s.engine.QueryRows(ctx, selfTimesSQL(cfg)); err == nil {
		for _, r := range rows {
			self[operationKey{rowString(r, "component"), rowString(r, "name")}] = rowNumber(r, "self_ms")
		}
	}
	suggestions := rank(operationsFromRows(rows), self, cfg, now)
	hours := min(cfg.AnalysisWindowHours, cfg.LogsDays*24)
	spikes, err := s.engine.QueryRows(ctx, fmt.Sprintf("SELECT process,countMerge(calls) count,maxMerge(cpu) cpu,maxMerge(rss) rss FROM otto_telemetry.spike_minutes WHERE minute>=now()-INTERVAL %d HOUR GROUP BY process LIMIT 8 SETTINGS max_execution_time=5,max_memory_usage=67108864", hours))
	if err != nil {
		return nil, err
	}
	for _, r := range spikes {
		process := rowString(r, "process")
		cpu, rss := rowNumber(r, "cpu"), rowNumber(r, "rss")
		suggestions = append(suggestions, telemetry.Suggestion{ID: suggestionID("resource", process, "resource.spike"), Kind: "resource", Component: process, Name: "resource.spike", Count: floatU64(rowNumber(r, "count")), WindowHours: hours, ObservedAt: now, Action: "Compare measured process CPU and RSS around this spike. If it recurs in the daemon, capture a native profile and inspect the sampled functions.", PeakCPUPercent: &cpu, PeakRSSMB: &rss})
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	for i := range suggestions {
		v := &suggestions[i]
		j := sort.SearchStrings(s.persisted.DismissedIDs, v.ID)
		v.Dismissed = j < len(s.persisted.DismissedIDs) && s.persisted.DismissedIDs[j] == v.ID
		for _, old := range s.persisted.Suggestions {
			if old.ID == v.ID && old.Dismissed {
				v.Dismissed = true
			}
		}
	}
	s.persisted.Suggestions = suggestions
	s.persisted.LastAnalysisAt = &now
	s.mu.Unlock()
	if err := s.savePersisted(); err != nil {
		return nil, err
	}
	return s.Suggestions(), nil
}
