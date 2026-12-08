package tailer

import (
	"encoding/json"
	"math"
	"otto/internal/serdejson"
	"otto/internal/transcript"
	"sort"
	"strings"
)

const nativeTotalsCap = 100000

type nativeState struct {
	totals   map[string]nativeTotals
	aliases  map[string]string
	nextSeq  uint64
	dirty    bool
	agyFiles map[string]agyFileState
}
type nativeTotals struct {
	Usage     transcript.ParsedUsage `json:"usage"`
	CostTicks *uint64                `json:"cost_ticks"`
	Seq       uint64                 `json:"seq,omitempty"`
}
type agyFileState struct {
	FP   string  `json:"fp"`
	Mark agyMark `json:"mark"`
}
type agyMark struct {
	Steps *int64  `json:"steps,omitempty"`
	Gens  *int64  `json:"gens,omitempty"`
	Model *string `json:"model,omitempty"`
	TS    *int64  `json:"ts,omitempty"`
}
type nativeDelta struct {
	usage transcript.ParsedUsage
	cost  *float64
}

func newNativeState() *nativeState {
	return &nativeState{totals: map[string]nativeTotals{}, aliases: map[string]string{}, agyFiles: map[string]agyFileState{}}
}
func (s *nativeState) ensure() {
	if s.totals == nil {
		s.totals = map[string]nativeTotals{}
	}
	if s.aliases == nil {
		s.aliases = map[string]string{}
	}
	if s.agyFiles == nil {
		s.agyFiles = map[string]agyFileState{}
	}
}
func (s *nativeState) forgetPrefixes(prefixes []string) {
	if len(prefixes) == 0 {
		return
	}
	gone := func(key string) bool {
		for _, p := range prefixes {
			if strings.HasPrefix(key, p) {
				return true
			}
		}
		return false
	}
	before := len(s.totals) + len(s.aliases)
	for key := range s.totals {
		if gone(key) {
			delete(s.totals, key)
		}
	}
	for key, value := range s.aliases {
		if gone(key) || gone(value) {
			delete(s.aliases, key)
		}
	}
	if len(s.totals)+len(s.aliases) != before {
		s.dirty = true
	}
}
func (s *nativeState) forgetGrokFiles(files []string) {
	prefixes := make([]string, len(files))
	for i, p := range files {
		prefixes[i] = "grok:" + p + ":"
	}
	s.forgetPrefixes(prefixes)
}
func (s *nativeState) enforceCapAt(capacity int) {
	if len(s.totals) <= capacity {
		return
	}
	excess := len(s.totals) - capacity + capacity/10
	seqs := make([]uint64, 0, len(s.totals))
	for _, v := range s.totals {
		seqs = append(seqs, v.Seq)
	}
	sort.Slice(seqs, func(i, j int) bool { return seqs[i] < seqs[j] })
	cutoff := seqs[excess-1]
	below := 0
	for _, seq := range seqs {
		if seq < cutoff {
			below++
		}
	}
	ties := excess - below
	removed := map[string]bool{}
	for key, value := range s.totals {
		drop := value.Seq < cutoff
		if value.Seq == cutoff && ties > 0 {
			ties--
			drop = true
		}
		if drop {
			removed[key] = true
			delete(s.totals, key)
		}
	}
	for key, value := range s.aliases {
		if removed[key] || removed[value] {
			delete(s.aliases, key)
		}
	}
	s.dirty = true
}
func (s *nativeState) deltaAliased(key string, aliases []string, usage transcript.ParsedUsage, cost *float64) *nativeDelta {
	s.ensure()
	all := append([]string{key}, aliases...)
	canonical := key
	for _, alias := range all {
		if found, ok := s.aliases[alias]; ok {
			canonical = found
			break
		}
		if _, ok := s.totals[alias]; ok {
			canonical = alias
			break
		}
	}
	for _, alias := range all {
		if old, ok := s.aliases[alias]; !ok || old != canonical {
			s.aliases[alias] = canonical
			s.dirty = true
		}
	}
	return s.delta(canonical, usage, cost)
}
func satSub(now, old uint64) uint64 {
	if now > old {
		return now - old
	}
	return 0
}
func maxU64(a, b uint64) uint64 {
	if a > b {
		return a
	}
	return b
}
func (s *nativeState) delta(key string, usage transcript.ParsedUsage, cost *float64) *nativeDelta {
	s.ensure()
	if _, ok := s.totals[key]; !ok {
		s.enforceCapAt(nativeTotalsCap)
	}
	old := s.totals[key]
	delta := transcript.ParsedUsage{Model: usage.Model, Input: satSub(usage.Input, old.Usage.Input), Output: satSub(usage.Output, old.Usage.Output), CacheRead: satSub(usage.CacheRead, old.Usage.CacheRead), CacheWrite: satSub(usage.CacheWrite, old.Usage.CacheWrite)}
	var ticks *uint64
	var costDelta *float64
	if cost != nil && !math.IsNaN(*cost) && !math.IsInf(*cost, 0) && *cost >= 0 {
		rounded := math.Round(*cost * 1e10)
		v := uint64(0)
		if rounded >= float64(uint64(math.MaxUint64)) {
			v = math.MaxUint64
		} else if rounded > 0 {
			v = uint64(rounded)
		}
		ticks = &v
		previous := uint64(0)
		if old.CostTicks != nil {
			previous = *old.CostTicks
		}
		d := float64(satSub(v, previous)) / 1e10
		costDelta = &d
	}
	old.Usage.Input = maxU64(old.Usage.Input, usage.Input)
	old.Usage.Output = maxU64(old.Usage.Output, usage.Output)
	old.Usage.CacheRead = maxU64(old.Usage.CacheRead, usage.CacheRead)
	old.Usage.CacheWrite = maxU64(old.Usage.CacheWrite, usage.CacheWrite)
	old.Usage.Model = usage.Model
	if ticks != nil {
		prior := uint64(0)
		if old.CostTicks != nil {
			prior = *old.CostTicks
		}
		n := maxU64(prior, *ticks)
		old.CostTicks = &n
	}
	if delta.Input == 0 && delta.Output == 0 && delta.CacheRead == 0 && delta.CacheWrite == 0 && (costDelta == nil || *costDelta == 0) {
		s.totals[key] = old
		return nil
	}
	s.nextSeq++
	old.Seq = s.nextSeq
	s.totals[key] = old
	return &nativeDelta{delta, costDelta}
}
func (s nativeState) MarshalJSON() ([]byte, error) {
	totals, aliases, files := s.totals, s.aliases, s.agyFiles
	if totals == nil {
		totals = map[string]nativeTotals{}
	}
	if aliases == nil {
		aliases = map[string]string{}
	}
	if files == nil {
		files = map[string]agyFileState{}
	}
	return json.Marshal(struct {
		Totals   map[string]nativeTotals `json:"totals"`
		Aliases  map[string]string       `json:"aliases"`
		NextSeq  uint64                  `json:"next_seq"`
		AGYFiles map[string]agyFileState `json:"agy_files"`
	}{totals, aliases, s.nextSeq, files})
}
func usageSchema() serdejson.Schema {
	return serdejson.Schema{Name: "ParsedUsage", Fields: []serdejson.Field{{Name: "model", Kind: serdejson.String, Required: true}, {Name: "input", Kind: serdejson.Uint64, Required: true}, {Name: "output", Kind: serdejson.Uint64, Required: true}, {Name: "cache_read", Kind: serdejson.Uint64, Required: true}, {Name: "cache_write", Kind: serdejson.Uint64, Required: true}}}
}
func totalsSchema() serdejson.Schema {
	usage := usageSchema()
	return serdejson.Schema{Name: "NativeTotals", Fields: []serdejson.Field{{Name: "usage", Kind: serdejson.Struct, Schema: &usage, Required: true}, {Name: "cost_ticks", Kind: serdejson.Uint64, Nullable: true}, {Name: "seq", Kind: serdejson.Uint64, Default: true}}}
}
func markSchema() serdejson.Schema {
	return serdejson.Schema{Name: "Mark", Fields: []serdejson.Field{{Name: "steps", Kind: serdejson.Int64, Nullable: true, Default: true}, {Name: "gens", Kind: serdejson.Int64, Nullable: true, Default: true}, {Name: "model", Kind: serdejson.String, Nullable: true, Default: true}, {Name: "ts", Kind: serdejson.Int64, Nullable: true, Default: true}}}
}
func fileStateSchema() serdejson.Schema {
	mark := markSchema()
	return serdejson.Schema{Name: "FileState", Fields: []serdejson.Field{{Name: "fp", Kind: serdejson.String, Required: true}, {Name: "mark", Kind: serdejson.Struct, Schema: &mark, Default: true}}}
}
func selected(raw []byte, schema serdejson.Schema) (map[string]json.RawMessage, error) {
	m, e := serdejson.Parse(raw, schema)
	if e != nil {
		return nil, e
	}
	return m, nil
}
func decodeSelected(raw []byte, schema serdejson.Schema, dst any) error {
	m, e := selected(raw, schema)
	if e != nil {
		return e
	}
	b, e := json.Marshal(m)
	if e != nil {
		return e
	}
	return json.Unmarshal(b, dst)
}
func (s *nativeState) UnmarshalJSON(raw []byte) error {
	totals, file := totalsSchema(), fileStateSchema()
	fields, err := selected(raw, serdejson.Schema{Name: "NativeState", Fields: []serdejson.Field{{Name: "totals", Kind: serdejson.Map, Required: true, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: &totals}}, {Name: "aliases", Kind: serdejson.Map, Default: true, Element: &serdejson.Field{Kind: serdejson.String}}, {Name: "next_seq", Kind: serdejson.Uint64, Default: true}, {Name: "agy_files", Kind: serdejson.Map, Default: true, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: &file}}}})
	if err != nil {
		return err
	}
	out := newNativeState()
	if raw, ok := fields["next_seq"]; ok {
		_ = json.Unmarshal(raw, &out.nextSeq)
	}
	if raw, ok := fields["aliases"]; ok {
		m, e := serdejson.ParseStringMap(raw)
		if e != nil {
			return e
		}
		out.aliases = m
	}
	entries, parseErr := serdejson.ParseMap(fields["totals"], serdejson.Field{Kind: serdejson.Struct, Schema: &totals})
	if parseErr != nil {
		return parseErr
	}
	for key, raw := range entries {
		parts, e := selected(raw, totals)
		if e != nil {
			return e
		}
		var v nativeTotals
		if e = decodeSelected(parts["usage"], usageSchema(), &v.Usage); e != nil {
			return e
		}
		if r, ok := parts["cost_ticks"]; ok {
			_ = json.Unmarshal(r, &v.CostTicks)
		}
		if r, ok := parts["seq"]; ok {
			_ = json.Unmarshal(r, &v.Seq)
		}
		out.totals[key] = v
	}
	if raw, ok := fields["agy_files"]; ok {
		entries, parseErr := serdejson.ParseMap(raw, serdejson.Field{Kind: serdejson.Struct, Schema: &file})
		if parseErr != nil {
			return parseErr
		}
		for key, raw := range entries {
			parts, e := selected(raw, file)
			if e != nil {
				return e
			}
			var state agyFileState
			_ = json.Unmarshal(parts["fp"], &state.FP)
			if r, ok := parts["mark"]; ok {
				if e = decodeSelected(r, markSchema(), &state.Mark); e != nil {
					return e
				}
			}
			out.agyFiles[key] = state
		}
	}
	*s = *out
	return nil
}
