package k8s

import (
	"context"
	"errors"

	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/state"
)

var ErrMonitorEventProjectionUnavailable = errors.New("verified monitor event projection unavailable")

type MonitorEventsQuery struct {
	Window, Class, Workload *string
	Limit                   *uint32
	NS                      *string
}

// MonitorEventProjection may recognize the operation but decline a legacy
// batch. A nil result then uses the host decoder on the same already-read rows.
type MonitorEventProjection func(context.Context, []string, bool) (values []any, supported bool)
type PrepareMonitorEventProjection func(context.Context) MonitorEventProjection

type MonitorEventReader struct {
	Store             *state.Store
	Sink              MonitorSink
	Prepare           PrepareMonitorEventProjection
	RequireProjection bool
}

func (s MonitorEventReader) Read(ctx context.Context, user identity.User, id string, q MonitorEventsQuery) ([]any, error) {
	scope, err := RequireMetrics(ctx, s.Store, user, id, q.NS)
	if err != nil {
		return nil, err
	}
	var requestedWindow string
	if q.Window != nil {
		requestedWindow = *q.Window
	}
	window, err := ParseMonitorWindow(requestedWindow)
	if err != nil {
		return nil, err
	}
	if err = CheckMonitorIdent("class", q.Class); err != nil {
		return nil, err
	}
	if err = CheckMonitorIdent("workload", q.Workload); err != nil {
		return nil, err
	}
	cluster, err := NewClustersRepo(s.Store).Get(ctx, id)
	if err != nil {
		return nil, err
	}
	var projection MonitorEventProjection
	if s.Prepare != nil {
		projection = s.Prepare(ctx)
	}
	if projection == nil && s.RequireProjection {
		return nil, ErrMonitorEventProjectionUnavailable
	}
	if s.Sink == nil || !s.Sink.Available() {
		return nil, core.Error{Kind: core.Conflict, Detail: "usage engine (ClickHouse) is not available"}
	}
	limit := uint32(200)
	if q.Limit != nil {
		limit = *q.Limit
	}
	sql := MonitorEventsSQL(cluster.ID, scope.SelectNamespaces(q.NS), window, q.Class, q.Workload, limit)
	rows, err := s.Sink.QueryRows(ctx, sql)
	if err != nil {
		return nil, err
	}
	var values []any
	if projection != nil {
		details := make([]string, 0, len(rows))
		for _, row := range rows {
			if object, ok := row.(map[string]any); ok {
				if raw, ok := object["detail"].(string); ok {
					details = append(details, raw)
				}
			}
		}
		projected, supported := projection(ctx, details, s.RequireProjection)
		if projected != nil && len(projected) != len(details) {
			supported = false
		}
		if !supported && s.RequireProjection {
			return nil, ErrMonitorEventProjectionUnavailable
		}
		if supported {
			values = projected
		}
	}
	return monitorEventResponse(rows, values), nil
}

func monitorEventResponse(rows []any, details []any) []any {
	out := make([]any, 0, len(rows))
	index := 0
	for _, row := range rows {
		copy := cloneEventValue(row)
		if object, ok := copy.(map[string]any); ok {
			if raw, ok := object["detail"].(string); ok {
				if details == nil {
					object["detail"], _ = DecodeMonitorValue([]byte(raw))
				} else {
					object["detail"] = details[index]
					index++
				}
			}
		}
		out = append(out, copy)
	}
	return out
}

func cloneEventValue(value any) any {
	switch v := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))
		for key, item := range v {
			out[key] = cloneEventValue(item)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = cloneEventValue(item)
		}
		return out
	case []string:
		return append([]string{}, v...)
	default:
		return value
	}
}
