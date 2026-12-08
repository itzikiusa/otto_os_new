package telemetrycollector

import (
	"context"
	"encoding/json"
	"errors"
	"otto/internal/serdejson"
	"otto/internal/telemetry"
	"strconv"
	"strings"
)

func storedNano(value any) uint64 {
	switch v := value.(type) {
	case string:
		if strings.HasPrefix(v, "+") {
			v = v[1:]
		}
		n, _ := strconv.ParseUint(v, 10, 64)
		return n
	case json.Number:
		n, e := serdejson.NormalizeNumber(v.String())
		if e != nil || strings.ContainsAny(n.String(), "-.eE") {
			return 0
		}
		u, _ := strconv.ParseUint(n.String(), 10, 64)
		return u
	}
	return 0
}
func (s *Service) Trace(ctx context.Context, id string) ([]telemetry.SpanRecord, error) {
	if !telemetry.ValidID(id, 32) {
		return nil, errors.New("invalid trace ID")
	}
	if !s.beginJob() {
		return nil, errors.New("telemetry collector closed")
	}
	defer s.endJob()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(s.stopContext, cancel)
	defer stop()
	s.refreshOnRead()
	rows, err := s.engine.QueryRows(ctx, traceSQL(id, s.Config().TracesDays))
	if err != nil {
		return nil, err
	}
	out := make([]telemetry.SpanRecord, 0, len(rows))
	for _, row := range rows {
		object, _ := row.(map[string]any)
		attributes, _ := object["SpanAttributes"].(map[string]any)
		component, _ := attributes["otto.component"].(string)
		var status *string
		if v, ok := attributes["otto.status"].(string); ok {
			status = &v
		}
		parent := rowString(row, "ParentSpanId")
		var parentID *string
		if parent != "" {
			parentID = &parent
		}
		name := rowString(row, "SpanName")
		for strings.HasSuffix(name, cancelledSuffix) {
			name = strings.TrimSuffix(name, cancelledSuffix)
		}
		owned := map[string]any{}
		for k, v := range attributes {
			if k != "otto.component" && k != "otto.status" {
				owned[k] = v
			}
		}
		// QueryRows owns its parsed source Value. No float conversion of nanoseconds
		// and no current ingestion time-window validation on historical records.
		out = append(out, telemetry.SpanRecord{TraceID: rowString(row, "TraceId"), SpanID: rowString(row, "SpanId"), ParentSpanID: parentID, Name: name, Component: component, Kind: strings.ToLower(rowString(row, "SpanKind")), StartUnixNano: storedNano(object["started"]), DurationMS: rowNumber(row, "Duration") / 1e6, Status: spanStatus(rowString(row, "StatusCode"), status), Attributes: owned})
	}
	return out, nil
}
