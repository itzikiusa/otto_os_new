package transcript

import (
	"encoding/json"
	"fmt"
	"github.com/zeebo/xxh3"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

type SeenHash = xxh3.Uint128

func SeenKeyHash(key string) SeenHash  { return xxh3.HashString128(key) }
func EncodeSeenHash(h SeenHash) string { return fmt.Sprintf("%016x%016x", h.Hi, h.Lo) }
func decodeSeenEntry(entry string) SeenHash {
	if len(entry) == 32 {
		hi, e1 := strconv.ParseUint(entry[:16], 16, 64)
		lo, e2 := strconv.ParseUint(entry[16:], 16, 64)
		if e1 == nil && e2 == nil {
			return SeenHash{Hi: hi, Lo: lo}
		}
	}
	return SeenKeyHash(entry)
}

// One ordered 16-byte hash per key plus an open-addressed index of positions.
// Batched FIFO eviction rebuilds the index, avoiding per-insert O(cap) shifts.
// No raw transcript response IDs are retained in the persisted dedup set.
type SeenKeys struct {
	path             string
	checkpointOffset uint64
	cap              int
	order            []SeenHash
	index            []uint64
	pending          []SeenHash
	logLines         int
}

func LoadSeenKeys(path string, capacity int) *SeenKeys {
	if capacity < 1 {
		capacity = 1
	}
	s := &SeenKeys{path: path, cap: capacity}
	s.reindex()
	if raw, err := os.ReadFile(path); err == nil && utf8.Valid(raw) {
		if entries, ok := stringArray(ParseLine(string(raw))); ok {
			for _, entry := range entries {
				s.insertRaw(decodeSeenEntry(entry))
			}
		}
	}
	if raw, err := os.ReadFile(path + ".log"); err == nil && utf8.Valid(raw) {
		eachLine(string(raw), func(line string) {
			if line != "" {
				s.logLines++
				s.insertRaw(decodeSeenEntry(line))
			}
		})
	}
	if over := len(s.order) - s.cap; over > 0 {
		s.drop(over, false)
	}
	return s
}
func stringArray(v any) ([]string, bool) {
	items, ok := v.([]any)
	if !ok {
		return nil, false
	}
	out := make([]string, len(items))
	for i, v := range items {
		s, ok := v.(string)
		if !ok {
			return nil, false
		}
		out[i] = s
	}
	return out, true
}
func (h *SeenKeys) slot(hash SeenHash) (int, bool) {
	slot := int((hash.Hi ^ hash.Lo) & uint64(len(h.index)-1))
	for {
		entry := h.index[slot]
		if entry == 0 {
			return slot, false
		}
		if h.order[entry-1] == hash {
			return slot, true
		}
		slot = (slot + 1) & (len(h.index) - 1)
	}
}
func (s *SeenKeys) reindex() {
	size := 8
	target := len(s.order)
	// Sparse sets pay only for actual occupancy. Once full, reserve the same
	// eviction-batch headroom so a cap near a table-size boundary does not
	// alternate shrinking and growing its index on every batch.
	if target >= s.cap && target < s.cap+s.cap/16+1 {
		target = s.cap + s.cap/16 + 1
	}
	for size < target*2 {
		size *= 2
	}
	if len(s.index) != size {
		s.index = make([]uint64, size)
	} else {
		clear(s.index)
	}
	for i, hash := range s.order {
		slot, _ := s.slot(hash)
		s.index[slot] = uint64(i) + 1
	}
}
func (s *SeenKeys) insertRaw(hash SeenHash) bool {
	if len(s.index) == 0 {
		s.reindex()
	}
	slot, exists := s.slot(hash)
	if exists {
		return false
	}
	// Grow lazily, but cap the ordinary insertion buffer at the source FIFO's
	// full-batch bound. Unrestricted append growth can exceed the 4 MiB budget
	// near 100k keys. Oversized persisted inputs still use the original append
	// behavior after this bound, and are trimmed only after full replay.
	limit := s.cap + s.cap/16 + 1
	if len(s.order) == cap(s.order) && len(s.order) < limit {
		capacity := max(8, cap(s.order)*2)
		if capacity > limit {
			capacity = limit
		}
		next := make([]SeenHash, len(s.order), capacity)
		copy(next, s.order)
		s.order = next
	}
	s.order = append(s.order, hash)
	if len(s.order)*2 >= len(s.index) {
		s.reindex()
	} else {
		s.index[slot] = uint64(len(s.order))
	}
	return true
}
func (s *SeenKeys) drop(count int, advance bool) {
	copy(s.order, s.order[count:])
	clear(s.order[len(s.order)-count:])
	s.order = s.order[:len(s.order)-count]
	if advance {
		s.checkpointOffset += uint64(count)
	}
	s.reindex()
}
func (s *SeenKeys) evict() {
	if len(s.order) > s.cap+s.cap/16 {
		s.drop(len(s.order)-s.cap, true)
	}
}
func (s *SeenKeys) Contains(key string) bool { _, ok := s.slot(SeenKeyHash(key)); return ok }
func (s *SeenKeys) Insert(key string) bool   { return s.InsertHash(SeenKeyHash(key)) }
func (s *SeenKeys) InsertHash(hash SeenHash) bool {
	if !s.insertRaw(hash) {
		return false
	}
	s.pending = append(s.pending, hash)
	s.evict()
	return true
}
func (s *SeenKeys) Len() int         { return len(s.order) }
func (s *SeenKeys) IsEmpty() bool    { return len(s.order) == 0 }
func (s *SeenKeys) HasPending() bool { return len(s.pending) > 0 }
func (s *SeenKeys) ApproxHeapBytes() uint64 {
	return uint64(cap(s.order))*16 + uint64(cap(s.index))*8 + uint64(cap(s.pending))*16
}
func (s *SeenKeys) Checkpoint() any {
	chunks := map[string][]string{}
	for i, hash := range s.order {
		key := strconv.FormatUint((s.checkpointOffset+uint64(i))/256, 10)
		chunks[key] = append(chunks[key], EncodeSeenHash(hash))
	}
	return map[string]any{"offset": s.checkpointOffset, "chunks": chunks}
}
func (s *SeenKeys) RestoreCheckpoint(value any) error {
	v := ParseLine(string(SourceJSON(value)))
	wire, ok := v.(map[string]any)
	if !ok {
		return errUsageCheckpoint
	}
	offset, ok := wire["offset"].(json.Number)
	if !ok {
		return errUsageCheckpoint
	}
	number, err := strconv.ParseUint(string(offset), 10, 64)
	if err != nil {
		return errUsageCheckpoint
	}
	chunks, ok := wire["chunks"].(map[string]any)
	if !ok {
		return errUsageCheckpoint
	}
	type part struct {
		id   uint64
		keys []string
	}
	parts := []part{}
	for key, values := range chunks {
		id, err := rustUint(key)
		if err != nil {
			return errUsageCheckpoint
		}
		keys, ok := stringArray(values)
		if !ok {
			return errUsageCheckpoint
		}
		parts = append(parts, part{id, keys})
	}
	sort.Slice(parts, func(i, j int) bool { return parts[i].id < parts[j].id })
	s.checkpointOffset = number
	s.order = s.order[:0]
	s.reindex()
	for _, part := range parts {
		for _, key := range part.keys {
			s.insertRaw(decodeSeenEntry(key))
		}
	}
	s.evict()
	s.pending = s.pending[:0]
	return nil
}
func (s *SeenKeys) CheckpointCommitted() { s.pending = s.pending[:0] }
func (s *SeenKeys) AppendPending(compactAfter int) error {
	if len(s.pending) == 0 {
		return nil
	}
	if s.logLines+len(s.pending) > compactAfter {
		return s.Save()
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0700); err != nil {
		return err
	}
	var out strings.Builder
	out.Grow(len(s.pending) * 33)
	for _, hash := range s.pending {
		out.WriteString(EncodeSeenHash(hash))
		out.WriteByte('\n')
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
	s.logLines += len(s.pending)
	s.pending = s.pending[:0]
	if cap(s.pending) > 1024 {
		s.pending = make([]SeenHash, 0, 1024)
	}
	return nil
}
func (s *SeenKeys) Save() error {
	entries := make([]string, len(s.order))
	for i, h := range s.order {
		entries[i] = EncodeSeenHash(h)
	}
	raw, err := json.Marshal(entries)
	if err != nil {
		return err
	}
	if err = atomicUsageWrite(s.path, raw); err != nil {
		return err
	}
	if err = os.Remove(s.path + ".log"); err != nil && !os.IsNotExist(err) {
		return err
	}
	s.logLines = 0
	s.pending = s.pending[:0]
	return nil
}
