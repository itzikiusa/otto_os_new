package transcript

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"otto/internal/serdejson"
	"strconv"
	"unicode/utf8"
)

var errUsageCheckpoint = errors.New("invalid transcript usage checkpoint")

type codexCounters struct {
	Input      uint64 `json:"input"`
	Output     uint64 `json:"output"`
	CacheRead  uint64 `json:"cache_read"`
	CacheWrite uint64 `json:"cache_write"`
}
type codexCounterState struct {
	Counters map[string]codexCounters `json:"counters"`
	Order    []string                 `json:"order"`
}
type CodexCounterStore struct {
	path  string
	cap   int
	state codexCounterState
}

func LoadCodexCounterStore(path string, capacity int) *CodexCounterStore {
	if capacity < 1 {
		capacity = 1
	}
	s := &CodexCounterStore{path: path, cap: capacity, state: codexCounterState{Counters: map[string]codexCounters{}, Order: []string{}}}
	if raw, err := os.ReadFile(path); err == nil && utf8.Valid(raw) {
		if state, ok := parseCounterState(raw); ok {
			s.state = state
		}
	}
	order := []string{}
	for _, key := range s.state.Order {
		if _, exists := s.state.Counters[key]; exists {
			order = append(order, key)
		}
	}
	s.state.Order = order
	s.evict()
	return s
}
func parseCounterState(raw []byte) (codexCounterState, bool) {
	wire, ok := usageStruct(raw, "counters", "order")
	if !ok {
		return codexCounterState{}, false
	}
	state := codexCounterState{Counters: map[string]codexCounters{}, Order: []string{}}
	ok = eachRawMap(wire["counters"], func(key string, raw json.RawMessage) bool {
		fields, ok := usageStruct(raw, "input", "output", "cache_read", "cache_write")
		if !ok {
			return false
		}
		known := make([]uint64, 4)
		for i, name := range []string{"input", "output", "cache_read", "cache_write"} {
			value, exists := fields[name]
			if !exists {
				return false
			}
			number, err := serdejson.NormalizeNumber(string(value))
			if err != nil {
				return false
			}
			known[i], err = strconv.ParseUint(string(number), 10, 64)
			if err != nil {
				return false
			}
		}
		state.Counters[key] = codexCounters{known[0], known[1], known[2], known[3]}
		return true
	})
	if !ok {
		return codexCounterState{}, false
	}
	order, err := decodeSourceValue(wire["order"])
	if err != nil {
		return codexCounterState{}, false
	}
	keys, ok := stringArray(order)
	if !ok {
		return codexCounterState{}, false
	}
	state.Order = keys
	return state, true
}
func eachRawMap(raw []byte, visit func(string, json.RawMessage) bool) bool {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || raw[0] != '{' {
		return false
	}
	if _, err := serdejson.Parse(raw, serdejson.Schema{Name: "TranscriptUsageMap"}); err != nil {
		return false
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if _, err := decoder.Token(); err != nil {
		return false
	}
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return false
		}
		key, ok := token.(string)
		if !ok {
			return false
		}
		var value json.RawMessage
		if decoder.Decode(&value) != nil || !visit(key, value) {
			return false
		}
	}
	return true
}
func countersOf(u ParsedUsage) codexCounters {
	return codexCounters{u.Input, u.Output, u.CacheRead, u.CacheWrite}
}
func regressed(current, previous codexCounters) bool {
	return current.Input < previous.Input || current.Output < previous.Output || current.CacheRead < previous.CacheRead || current.CacheWrite < previous.CacheWrite
}
func (s *CodexCounterStore) Seed(id string, u ParsedUsage) {
	current := countersOf(u)
	if previous, ok := s.state.Counters[id]; ok && regressed(current, previous) {
		return
	}
	s.state.Counters[id] = current
	s.touch(id)
	s.evict()
}
func (s *CodexCounterStore) Apply(id string, u ParsedUsage) *ParsedUsage {
	current := countersOf(u)
	previous, exists := s.state.Counters[id]
	if !exists {
		s.Seed(id, u)
		if current != (codexCounters{}) {
			out := u
			return &out
		}
		return nil
	}
	if regressed(current, previous) {
		return nil
	}
	delta := ParsedUsage{Model: u.Model, Input: current.Input - previous.Input, Output: current.Output - previous.Output, CacheRead: current.CacheRead - previous.CacheRead, CacheWrite: current.CacheWrite - previous.CacheWrite}
	if delta.Input == 0 && delta.Output == 0 && delta.CacheRead == 0 && delta.CacheWrite == 0 {
		return nil
	}
	s.state.Counters[id] = current
	s.touch(id)
	s.evict()
	return &delta
}
func (s *CodexCounterStore) touch(id string) {
	out := s.state.Order[:0]
	for _, key := range s.state.Order {
		if key != id {
			out = append(out, key)
		}
	}
	s.state.Order = append(out, id)
}
func (s *CodexCounterStore) evict() {
	for len(s.state.Order) > s.cap {
		key := s.state.Order[0]
		s.state.Order = s.state.Order[1:]
		delete(s.state.Counters, key)
	}
}
func (s *CodexCounterStore) Len() int                { return len(s.state.Counters) }
func (s *CodexCounterStore) IsEmpty() bool           { return s.Len() == 0 }
func (s *CodexCounterStore) Contains(id string) bool { _, ok := s.state.Counters[id]; return ok }
func (s *CodexCounterStore) Checkpoint() any         { return ParseLine(string(SourceJSON(s.state))) }
func (s *CodexCounterStore) RestoreCheckpoint(value any) error {
	state, ok := parseCounterState(SourceJSON(value))
	if !ok {
		return errUsageCheckpoint
	}
	s.state = state
	s.evict()
	return nil
}
func (s *CodexCounterStore) Save() error {
	raw, err := json.Marshal(s.state)
	if err != nil {
		return err
	}
	return atomicUsageWrite(s.path, raw)
}
