package transcript

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"
)

type CursorStore struct {
	path         string
	offsets      map[string]uint64
	dirty        map[string]bool
	needsCompact bool
	logLines     int
}

func LoadCursorStore(path string) *CursorStore {
	s := &CursorStore{path: path, offsets: map[string]uint64{}, dirty: map[string]bool{}}
	if raw, err := os.ReadFile(path); err == nil && utf8.Valid(raw) {
		if values, ok := uintMap(ParseLine(string(raw))); ok {
			s.offsets = values
		}
	}
	if raw, err := os.ReadFile(path + ".log"); err == nil && utf8.Valid(raw) {
		lines := strings.Split(string(raw), "\n")
		for _, line := range lines[:len(lines)-1] {
			if tab := strings.LastIndexByte(line, '\t'); tab >= 0 {
				if value, err := rustUint(line[tab+1:]); err == nil {
					s.offsets[line[:tab]] = value
				}
			}
			s.logLines++
		}
	}
	return s
}
func uintMap(v any) (map[string]uint64, bool) {
	obj, ok := v.(map[string]any)
	if !ok {
		return nil, false
	}
	out := map[string]uint64{}
	for key, value := range obj {
		n, ok := value.(json.Number)
		if !ok {
			return nil, false
		}
		u, err := strconv.ParseUint(string(n), 10, 64)
		if err != nil {
			return nil, false
		}
		out[key] = u
	}
	return out, true
}
func rustUint(value string) (uint64, error) {
	if strings.HasPrefix(value, "+") {
		value = value[1:]
	}
	return strconv.ParseUint(value, 10, 64)
}
func (s *CursorStore) Get(path string) *uint64 {
	value, ok := s.offsets[lossyUTF8([]byte(path))]
	if !ok {
		return nil
	}
	return &value
}
func (s *CursorStore) Contains(path string) bool {
	_, ok := s.offsets[lossyUTF8([]byte(path))]
	return ok
}
func (s *CursorStore) Set(path string, offset uint64) {
	path = lossyUTF8([]byte(path))
	if old, ok := s.offsets[path]; !ok || old != offset {
		s.dirty[path] = true
	}
	s.offsets[path] = offset
}
func (s *CursorStore) SetIfChanged(path string, offset uint64) bool {
	if old := s.Get(path); old != nil && *old == offset {
		return false
	}
	s.Set(path, offset)
	return true
}
func (s *CursorStore) MarkDirty(path string) {
	path = lossyUTF8([]byte(path))
	if s.Contains(path) {
		s.dirty[path] = true
	}
}
func (s *CursorStore) IsDirty() bool { return s.needsCompact || len(s.dirty) > 0 }
func (s *CursorStore) Retain(keep func(string) bool) int {
	before := len(s.offsets)
	for key := range s.offsets {
		if !keep(key) {
			delete(s.offsets, key)
		}
	}
	removed := before - len(s.offsets)
	if removed > 0 {
		for key := range s.dirty {
			if !keep(key) {
				delete(s.dirty, key)
			}
		}
		s.needsCompact = true
	}
	return removed
}
func (s *CursorStore) Keys() []string {
	keys := make([]string, 0, len(s.offsets))
	for key := range s.offsets {
		keys = append(keys, key)
	}
	return keys
}
func (s *CursorStore) Len() int      { return len(s.offsets) }
func (s *CursorStore) IsEmpty() bool { return len(s.offsets) == 0 }
func (s *CursorStore) Checkpoint() any {
	out := map[string]any{}
	for key, offset := range s.offsets {
		out[key] = json.Number(strconv.FormatUint(offset, 10))
	}
	return out
}
func (s *CursorStore) RestoreCheckpoint(value any) error {
	values, ok := uintMap(ParseLine(string(SourceJSON(value))))
	if !ok {
		return errUsageCheckpoint
	}
	s.offsets = values
	s.dirty = map[string]bool{}
	s.needsCompact = false
	return nil
}
func (s *CursorStore) CheckpointCommitted() { s.dirty = map[string]bool{}; s.needsCompact = false }
func (s *CursorStore) Save() error {
	return s.saveFloored(func(_ string, off uint64) uint64 { return off })
}
func (s *CursorStore) saveFloored(floor func(string, uint64) uint64) error {
	out := map[string]uint64{}
	for key, offset := range s.offsets {
		out[key] = floor(key, offset)
	}
	raw, err := json.Marshal(out)
	if err != nil {
		return err
	}
	if err = atomicUsageWrite(s.path, raw); err != nil {
		return err
	}
	if err = os.Remove(s.path + ".log"); err != nil && !os.IsNotExist(err) {
		return err
	}
	s.dirty = map[string]bool{}
	s.needsCompact = false
	s.logLines = 0
	return nil
}
func (s *CursorStore) Persist(compactAfter int, floor func(string, uint64) uint64) error {
	if !s.IsDirty() {
		return nil
	}
	if floor == nil {
		floor = func(_ string, off uint64) uint64 { return off }
	}
	compact := s.needsCompact || s.logLines+len(s.dirty) > compactAfter
	for key := range s.dirty {
		if strings.ContainsAny(key, "\n\t") {
			compact = true
		}
	}
	if compact {
		return s.saveFloored(floor)
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0700); err != nil {
		return err
	}
	var out strings.Builder
	for key := range s.dirty {
		if offset, ok := s.offsets[key]; ok {
			out.WriteString(key)
			out.WriteByte('\t')
			out.WriteString(strconv.FormatUint(floor(key, offset), 10))
			out.WriteByte('\n')
		}
	}
	file, err := os.OpenFile(s.path+".log", os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = file.WriteString(out.String())
	closeErr := file.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	s.logLines += len(s.dirty)
	s.dirty = map[string]bool{}
	return nil
}
func atomicUsageWrite(path string, raw []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	stem := fileStem(path)
	tmp := path + ".json.tmp"
	if stem != nil {
		tmp = filepath.Join(filepath.Dir(path), *stem+".json.tmp")
	}
	if err := os.WriteFile(tmp, raw, 0600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
