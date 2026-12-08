package workflows

import (
	"crypto/sha256"
	"encoding/json"
	"otto/internal/orderedjson"
	"strings"
	"sync"
)

type projectionEntry struct {
	hash    [32]byte
	length  int
	summary json.RawMessage
}
type projectionMemo struct {
	sync.Mutex
	runs  map[string][]projectionEntry
	order []string
}

func (m *projectionMemo) Len() int { m.Lock(); defer m.Unlock(); return len(m.runs) }
func (s *Store) progressWrite(id string, nodes []NodeRunState) (string, string, error) {
	parts := make([]string, len(nodes))
	for i, n := range nodes {
		v, e := wire(n)
		if e != nil {
			return "", "", e
		}
		parts[i] = v
	}
	s.memo.Lock()
	prev := s.memo.runs[id]
	delete(s.memo.runs, id)
	s.memo.Unlock()
	next := make([]projectionEntry, len(parts))
	summaries := make([]string, len(parts))
	for i, part := range parts {
		hash := sha256.Sum256([]byte(part))
		var summary json.RawMessage
		if i < len(prev) && prev[i].hash == hash && prev[i].length == len(part) {
			summary = prev[i].summary
		} else {
			v, e := projectValue([]byte(part), false)
			if e != nil {
				return "", "", e
			}
			b, e := orderedjson.Marshal(v)
			if e != nil {
				return "", "", e
			}
			summary = b
		}
		next[i] = projectionEntry{hash, len(part), summary}
		summaries[i] = string(summary)
	}
	s.memo.Lock()
	if s.memo.runs == nil {
		s.memo.runs = map[string][]projectionEntry{}
	}
	order := s.memo.order[:0]
	for _, key := range s.memo.order {
		if key != id {
			order = append(order, key)
		}
	}
	s.memo.order = append(order, id)
	s.memo.runs[id] = next
	for len(s.memo.order) > 32 {
		delete(s.memo.runs, s.memo.order[0])
		s.memo.order = s.memo.order[1:]
	}
	s.memo.Unlock()
	return "[" + strings.Join(parts, ",") + "]", "[" + strings.Join(summaries, ",") + "]", nil
}
func (s *Store) MemoizedNodeSummary(id string, index int, node NodeRunState) (json.RawMessage, int, error) {
	raw, e := orderedjson.Marshal(node)
	if e != nil {
		return nil, 0, e
	}
	hash := sha256.Sum256(raw)
	s.memo.Lock()
	entries := s.memo.runs[id]
	if index >= 0 && index < len(entries) && entries[index].hash == hash && entries[index].length == len(raw) {
		p := append(json.RawMessage(nil), entries[index].summary...)
		s.memo.Unlock()
		return p, len(p), nil
	}
	s.memo.Unlock()
	p, e := NodeSummary(node)
	return p, len(p), e
}
