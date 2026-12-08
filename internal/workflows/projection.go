package workflows

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"otto/internal/orderedjson"
)

func detailVersion(raw []byte) (string, error) {
	v, e := orderedjson.Decode(raw)
	if e != nil {
		return "", e
	}
	b, e := orderedjson.Marshal(v)
	if e != nil {
		return "", e
	}
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:]), nil
}
func clipValue(v any, n int) any {
	s, ok := v.(string)
	if !ok {
		return nil
	}
	r := []rune(s)
	if len(r) > n {
		r = r[:n]
	}
	return string(r)
}
func projectValue(raw []byte, checkpoint bool) (*orderedjson.Object, error) {
	v, e := orderedjson.Decode(raw)
	if e != nil {
		return nil, e
	}
	obj, ok := v.(*orderedjson.Object)
	if !ok {
		return nil, invalid("workflow projection is not an object")
	}
	out := orderedjson.New()
	copyKeys := func(keys []string) {
		for _, k := range keys {
			if v, ok := obj.Get(k); ok {
				out.Set(k, v)
			}
		}
	}
	copyKeys([]string{"node_id", "status", "started_at", "duration_ms", "attempts", "sessions", "review_ids"})
	if checkpoint {
		copyKeys([]string{"loop_id", "iteration", "step_index", "kind", "name", "updated_at"})
		out.Set("input", nil)
	} else if value, _ := obj.Get("thread"); value != nil {
		if thread, ok := value.(*orderedjson.Object); ok {
			ref := orderedjson.New()
			for _, k := range []string{"thread_id", "runner", "provider", "model", "effort", "continued_from", "start_ordinal", "turns", "usage", "closed_at"} {
				if v, ok := thread.Get(k); ok {
					ref.Set(k, v)
				}
			}
			out.Set("thread", ref)
		}
	}
	ev, _ := obj.Get("error")
	out.Set("error", clipValue(ev, 1024))
	out.Set("output", nil)
	out.Set("logs", []any{})
	logs, _ := obj.Get("logs")
	list, _ := logs.([]any)
	out.Set("log_count", len(list))
	ov, _ := obj.Get("output")
	out.Set("has_output", ov != nil)
	version, e := detailVersion(raw)
	if e != nil {
		return nil, e
	}
	out.Set("detail_version", version)
	if av, ok := obj.Get("activity"); ok && av != nil {
		if activity, ok := av.(*orderedjson.Object); ok {
			for _, k := range []string{"phase", "hold_reason"} {
				v, _ := activity.Get(k)
				activity.Set(k, clipValue(v, 512))
			}
			if a, ok := activity.Get("subagents"); ok {
				if list, ok := a.([]any); ok && len(list) > 32 {
					activity.Set("subagents", list[:32])
				}
			}
			out.Set("activity", activity)
		}
	}
	return out, nil
}
func NodeSummary(n NodeRunState) (json.RawMessage, error) {
	raw, e := orderedjson.Marshal(n)
	if e != nil {
		return nil, e
	}
	p, e := projectValue(raw, false)
	if e != nil {
		return nil, e
	}
	return orderedjson.Marshal(p)
}
func checkpointProjection(c WorkflowCheckpoint) (string, error) {
	raw, e := orderedjson.Marshal(c)
	if e != nil {
		return "", e
	}
	p, e := projectValue(raw, true)
	if e != nil {
		return "", e
	}
	return wire(p)
}
