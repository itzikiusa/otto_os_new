package livetail

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"otto/internal/transcript"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
)

const (
	TailInputCap   = 8 << 20
	TailRecordCap  = 16384
	TailBytesCap   = 32 << 20
	TotalTailBytes = 128 << 20
	EventCap       = 64 << 10
	TrimText       = 4 << 10
)

var retained atomic.Uint64

func budgetError() error { return errors.New("transcript live fold budget exceeded") }
func reserveTotal(total *atomic.Uint64, extra uint64) bool {
	for {
		n := total.Load()
		if extra > TotalTailBytes || n > TotalTailBytes-extra {
			return false
		}
		if total.CompareAndSwap(n, n+extra) {
			return true
		}
	}
}

type tailBudget struct {
	bytes uint64
	total *atomic.Uint64
}

func (b *tailBudget) reserve(n uint64) error {
	if n > TailBytesCap {
		return budgetError()
	}
	if n <= b.bytes {
		return nil
	}
	if b.total == nil {
		b.total = &retained
	}
	if !reserveTotal(b.total, n-b.bytes) {
		return budgetError()
	}
	b.bytes = n
	return nil
}
func (b *tailBudget) release() {
	if b.bytes > 0 {
		b.total.Add(^uint64(b.bytes - 1))
		b.bytes = 0
	}
}
func foldCharge(bytes, records uint64) uint64 { return bytes*4 + records*2048 }

type tailState struct {
	folder        *transcript.Folder
	tailer        *transcript.Tailer
	subagents     *transcript.SubagentScanner
	budget        tailBudget
	retired       bool
	sidecarCharge uint64
}

func (st *tailState) release() { st.budget.release() }

// live owns a single transcript generation. Its mutex protects incremental
// state and snapshots; registry publication uses a separate ownership lock.
type live struct {
	provider transcript.Provider
	path     string
	mu       sync.Mutex
	state    *tailState
	settled  chan struct{}
}

func refold(provider transcript.Provider, path string, opts transcript.FoldOpts) (*tailState, error) {
	f, e := os.Open(path)
	if e != nil {
		return nil, e
	}
	defer f.Close()
	m, e := f.Stat()
	if e != nil {
		return nil, e
	}
	if m.Size() > TailInputCap {
		return nil, budgetError()
	}
	raw, e := io.ReadAll(io.LimitReader(f, TailInputCap+1))
	if e != nil {
		return nil, e
	}
	records := bytes.Count(raw, []byte{'\n'})
	if len(raw) > TailInputCap || records > TailRecordCap {
		return nil, budgetError()
	}
	st := &tailState{folder: transcript.NewFolder(provider, opts), subagents: transcript.NewSubagentScanner()}
	complete := false
	defer func() {
		if !complete {
			st.release()
		}
	}()
	if provider == transcript.ProviderClaude {
		st.sidecarCharge, e = transcript.SubagentCharge(path)
		if e != nil {
			return nil, e
		}
	}
	if e = st.budget.reserve(foldCharge(uint64(len(raw)), uint64(records)) + st.sidecarCharge); e != nil {
		return nil, e
	}
	if provider == transcript.ProviderClaude {
		st.subagents.Refresh(path)
		st.folder.SetSubagents(st.subagents.Tree())
	}
	st.folder.SeedBytes(raw)
	st.tailer = transcript.TailerAt(path, uint64(len(raw)))
	nl := bytes.LastIndexByte(raw, '\n')
	st.tailer.PartialLine = append([]byte{}, raw[nl+1:]...)
	complete = true
	return st, nil
}
func (st *tailState) refresh(provider transcript.Provider, path string) error {
	if provider != transcript.ProviderClaude || !st.subagents.NeedsRefresh(path) {
		return nil
	}
	charge, e := transcript.SubagentCharge(path)
	if e != nil {
		return e
	}
	if e = st.budget.reserve(foldCharge(st.tailer.Offset, st.folder.RecordCount()) + charge); e != nil {
		return e
	}
	st.sidecarCharge = charge
	if st.subagents.Refresh(path) {
		st.folder.SetSubagents(st.subagents.Tree())
	}
	return nil
}

type stepResult struct {
	turns     []json.RawMessage
	cursor    string
	oversize  bool
	artifacts []transcript.Artifact
}

func (st *tailState) retire() *stepResult {
	st.retired = true
	return &stepResult{turns: []json.RawMessage{}, cursor: strconv.FormatUint(st.folder.RecordCount(), 10), oversize: true}
}
func (st *tailState) step(lv *live, opts func() transcript.FoldOpts, known map[string]bool) *stepResult {
	m, e := os.Stat(lv.path)
	if e != nil {
		return nil
	}
	sourceLen := uint64(m.Size())
	if sourceLen > TailInputCap || st.budget.reserve(foldCharge(sourceLen, st.folder.RecordCount())+st.sidecarCharge) != nil {
		return st.retire()
	}
	remaining := uint64(0)
	if st.folder.RecordCount() < TailRecordCap {
		remaining = TailRecordCap - st.folder.RecordCount()
	}
	delta, e := st.tailer.PollUpTo(sourceLen, remaining)
	if e != nil {
		if strings.Contains(e.Error(), "budget") {
			return st.retire()
		}
		return nil
	}
	if len(delta.Records) == 0 && !delta.Restarted {
		return nil
	}
	if st.budget.reserve(foldCharge(st.tailer.Offset, st.folder.RecordCount()+uint64(len(delta.Records)))+st.sidecarCharge) != nil {
		return st.retire()
	}
	prev := st.folder.RecordCount()
	needsRefold := delta.Restarted
	if needsRefold {
		prev = 0
	} else {
		for _, r := range delta.Records {
			if st.folder.Push(r) {
				needsRefold = true
				break
			}
		}
	}
	if needsRefold {
		fresh, e := refold(lv.provider, lv.path, opts())
		if e != nil {
			return st.retire()
		}
		st.release()
		*st = *fresh
	} else if st.refresh(lv.provider, lv.path) != nil {
		return st.retire()
	}
	turns := st.folder.TurnsSince(prev)
	raw := make([]json.RawMessage, 0, len(turns))
	for _, t := range turns {
		raw = append(raw, json.RawMessage(transcript.SourceJSON(t)))
	}
	raw, size := trimOversized(raw)
	artifacts := []transcript.Artifact{}
	for _, a := range st.folder.Artifacts() {
		if !known[a.ID] {
			known[a.ID] = true
			artifacts = append(artifacts, a)
		}
	}
	cursor := st.folder.RecordCount()
	if cursor > 0 {
		cursor--
	}
	return &stepResult{raw, strconv.FormatUint(cursor, 10), size > EventCap, artifacts}
}
func jsonSize(v []json.RawMessage) int {
	n := 2
	for i, r := range v {
		if !json.Valid(r) {
			return int(^uint(0) >> 1)
		}
		if i > 0 {
			n++
		}
		n += len(r)
	}
	return n
}

func trimOversized(raw []json.RawMessage) ([]json.RawMessage, int) {
	size := jsonSize(raw)
	if size <= EventCap {
		return raw, size
	}
	values := make([]map[string]any, len(raw))
	for i, r := range raw {
		d := json.NewDecoder(bytes.NewReader(r))
		d.UseNumber()
		if d.Decode(&values[i]) != nil {
			return raw, size
		}
	}
	for _, keep := range []int{TrimText, 1024, 256, 0} {
		for _, key := range []string{"text", "patch"} {
			if size <= EventCap {
				return raw, size
			}
			for _, turn := range values {
				blocks, _ := turn["blocks"].([]any)
				for _, v := range blocks {
					b, _ := v.(map[string]any)
					if b["kind"] != "tool_call" {
						continue
					}
					result, _ := b["result"].(map[string]any)
					s, ok := result[key].(string)
					if !ok || len(s) <= keep {
						continue
					}
					end := keep
					for end > 0 && (s[end]&0xc0) == 0x80 {
						end--
					}
					result[key] = s[:end]
					result["elided"] = true
				}
			}
			for i, v := range values {
				raw[i] = json.RawMessage(transcript.SourceJSON(v))
			}
			size = jsonSize(raw)
		}
	}
	return raw, size
}
