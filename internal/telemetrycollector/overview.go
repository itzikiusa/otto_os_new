package telemetrycollector

import (
	"context"
	"errors"
	"math"
	"otto/internal/telemetry"
	"sort"
	"time"
)

func (s *Service) refreshOnRead() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.closed && s.config.Enabled && (s.lastFlush == nil || time.Since(*s.lastFlush) >= 120*time.Second) {
		s.flushRequested = true
	}
}
func floatI64(n float64) int64 {
	if n >= float64(math.MaxInt64) {
		return math.MaxInt64
	}
	if n <= float64(math.MinInt64) {
		return math.MinInt64
	}
	return int64(n)
}
func (s *Service) Overview(ctx context.Context, hours uint32) (telemetry.Overview, error) {
	if !s.beginJob() {
		return telemetry.Overview{}, errors.New("telemetry collector closed")
	}
	defer s.endJob()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(s.stopContext, cancel)
	defer stop()
	cfg := s.Config()
	hours = max(uint32(1), min(hours, cfg.MetricsDays*24))
	s.refreshOnRead()
	empty := telemetry.Overview{Hours: hours, Operations: []telemetry.OperationSummary{}, Resources: []telemetry.ResourcePoint{}, Status: s.Status()}
	if !s.Enabled() {
		rows, err := s.engine.QueryRows(ctx, "SELECT count() n FROM system.tables WHERE database='otto_telemetry' AND name='operation_minutes'")
		if err != nil || len(rows) == 0 || rowNumber(rows[0], "n") <= 0 {
			return empty, nil
		}
	}
	rows, err := s.engine.QueryRows(ctx, operationsSQL(min(hours, s.Config().TracesDays*24)))
	if err != nil {
		return empty, err
	}
	operations := operationsFromRows(rows)
	rows, err = s.engine.QueryRows(ctx, resourcesSQL(hours))
	if err != nil {
		return empty, err
	}
	type key struct {
		time    int64
		process string
	}
	points := map[key]telemetry.ResourcePoint{}
	for _, row := range rows {
		k := key{floatI64(rowNumber(row, "timestamp")), rowString(row, "process")}
		p, ok := points[k]
		if !ok {
			p = telemetry.ResourcePoint{Timestamp: k.time, Process: k.process}
		}
		v := rowNumber(row, "value")
		switch rowString(row, "metric") {
		case "otto.process.cpu":
			p.CPUPercent = &v
		case "otto.process.rss":
			p.RSSMB = &v
		case "otto.host.load":
			p.HostLoad = &v
		}
		points[k] = p
	}
	keys := make([]key, 0, len(points))
	for k := range points {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].time != keys[j].time {
			return keys[i].time < keys[j].time
		}
		return keys[i].process < keys[j].process
	})
	resources := make([]telemetry.ResourcePoint, 0, len(keys))
	for _, k := range keys {
		resources = append(resources, points[k])
	}
	return telemetry.Overview{Hours: hours, Operations: operations, Resources: resources, Status: s.Status()}, nil
}
