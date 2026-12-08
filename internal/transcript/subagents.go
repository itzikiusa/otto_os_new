package transcript

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	SubagentChargeCap   = 8 * 1024 * 1024
	metaBytesCap        = 1024 * 1024
	SubagentRestatEvery = 10 * time.Second
)

func SubagentsDir(path string) *string {
	stem := fileStem(path)
	if stem == nil {
		return nil
	}
	parent := ParentPath(path)
	if parent == nil {
		return nil
	}
	dir := JoinPath(*parent, *stem, "subagents")
	return &dir
}
func SubagentPath(path, id string) *string {
	if id == "" {
		return nil
	}
	for _, c := range id {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return nil
		}
	}
	dir := SubagentsDir(path)
	if dir == nil {
		return nil
	}
	value := JoinPath(*dir, "agent-"+id+".jsonl")
	return &value
}
func fileStem(path string) *string {
	name := filepath.Base(path)
	if name == "." || name == ".." || name == string(filepath.Separator) || !utf8.ValidString(name) {
		return nil
	}
	if dot := strings.LastIndexByte(name, '.'); dot > 0 {
		name = name[:dot]
	}
	return &name
}
func metadataBudgetError() error {
	return errors.New("transcript resource limit: subagent metadata exceeds its budget")
}
func metaID(name string) *string {
	if !utf8.ValidString(name) || !strings.HasSuffix(name, ".meta.json") {
		return nil
	}
	id := strings.TrimSuffix(name, ".meta.json")
	id = strings.TrimPrefix(id, "agent-")
	return &id
}
func SubagentCharge(path string) (uint64, error) {
	dir := SubagentsDir(path)
	if dir == nil {
		return 0, nil
	}
	entries, err := os.ReadDir(*dir)
	if os.IsNotExist(err) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	var charge uint64
	for _, entry := range entries {
		if metaID(entry.Name()) == nil {
			continue
		}
		stat, err := os.Stat(JoinPath(*dir, entry.Name()))
		if err != nil {
			return 0, err
		}
		size := uint64(stat.Size())
		if size > metaBytesCap {
			return 0, metadataBudgetError()
		}
		charge = satAdd(satAdd(charge, size*8), 2048)
		if charge > SubagentChargeCap {
			return 0, metadataBudgetError()
		}
	}
	return charge, nil
}
func ReadSubagentsLimited(path string) ([]SubagentMeta, error) {
	if _, err := SubagentCharge(path); err != nil {
		return nil, err
	}
	return ReadSubagents(path), nil
}
func ReadSubagents(path string) []SubagentMeta {
	out := []SubagentMeta{}
	dir := SubagentsDir(path)
	if dir == nil {
		return out
	}
	entries, err := os.ReadDir(*dir)
	if err != nil {
		return out
	}
	for _, entry := range entries {
		if id := metaID(entry.Name()); id != nil {
			if meta := readMeta(JoinPath(*dir, entry.Name()), *id); meta != nil {
				out = append(out, *meta)
			}
		}
	}
	sortTree(out)
	return out
}
func readMeta(path, id string) *SubagentMeta {
	file, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, metaBytesCap+1))
	if err != nil || len(raw) > metaBytesCap || !utf8.Valid(raw) {
		return nil
	}
	v, parseErr := decodeSourceValue(raw)
	if parseErr != nil {
		return nil
	}
	depth := uint64(1)
	if n := U64Of(v, "spawnDepth"); n != nil {
		depth = *n
	}
	return &SubagentMeta{AgentID: stringOr(at(v, "agentId"), id), ParentAgentID: stringValue(at(v, "parentAgentId")), Depth: uint32(depth), AgentType: stringOr(at(v, "agentType"), "agent"), Description: text(at(v, "description")), Model: stringValue(at(v, "model")), ToolUseID: stringValue(at(v, "toolUseId"))}
}
func sortTree(tree []SubagentMeta) {
	sort.SliceStable(tree, func(i, j int) bool {
		return tree[i].Depth < tree[j].Depth || tree[i].Depth == tree[j].Depth && tree[i].AgentID < tree[j].AgentID
	})
}

type cachedMeta struct {
	size   int64
	mtime  time.Time
	parsed *SubagentMeta
}
type SubagentScanner struct {
	dirMtime   time.Time
	files      map[string]cachedMeta
	incomplete bool
	lastWalk   time.Time
	tree       []SubagentMeta
}

func NewSubagentScanner() *SubagentScanner {
	return &SubagentScanner{files: map[string]cachedMeta{}, tree: []SubagentMeta{}}
}
func (s *SubagentScanner) Tree() []SubagentMeta { return cloneSubagents(s.tree) }
func (s *SubagentScanner) NeedsRefresh(path string) bool {
	dir := SubagentsDir(path)
	var mtime time.Time
	if dir != nil {
		if stat, err := os.Stat(*dir); err == nil {
			mtime = stat.ModTime()
		}
	}
	return s.lastWalk.IsZero() || time.Since(s.lastWalk) >= SubagentRestatEvery || s.incomplete || mtime.IsZero() || !mtime.Equal(s.dirMtime)
}
func (s *SubagentScanner) Refresh(path string) bool {
	dir := SubagentsDir(path)
	if dir == nil {
		return s.clear()
	}
	stat, err := os.Stat(*dir)
	if err != nil {
		return s.clear()
	}
	mtime := stat.ModTime()
	due := s.lastWalk.IsZero() || time.Since(s.lastWalk) >= SubagentRestatEvery
	if !due && !s.incomplete && !mtime.IsZero() && mtime.Equal(s.dirMtime) {
		return false
	}
	entries, err := os.ReadDir(*dir)
	if err != nil {
		return s.clear()
	}
	s.dirMtime = mtime
	s.lastWalk = time.Now()
	s.incomplete = false
	files := make(map[string]cachedMeta, len(s.files))
	for _, entry := range entries {
		id := metaID(entry.Name())
		if id == nil {
			continue
		}
		size := int64(-1)
		var mtime time.Time
		path := JoinPath(*dir, entry.Name())
		if stat, err := os.Stat(path); err == nil {
			size = stat.Size()
			mtime = stat.ModTime()
		}
		var parsed *SubagentMeta
		if cached, ok := s.files[entry.Name()]; ok && cached.parsed != nil && cached.size == size && !mtime.IsZero() && cached.mtime.Equal(mtime) {
			parsed = cached.parsed
		} else {
			parsed = readMeta(path, *id)
		}
		if parsed == nil {
			s.incomplete = true
		}
		files[entry.Name()] = cachedMeta{size: size, mtime: mtime, parsed: parsed}
	}
	s.files = files
	tree := []SubagentMeta{}
	for _, value := range files {
		if value.parsed != nil {
			tree = append(tree, *value.parsed)
		}
	}
	sortTree(tree)
	changed := !reflect.DeepEqual(tree, s.tree)
	s.tree = tree
	return changed
}
func (s *SubagentScanner) clear() bool {
	changed := len(s.tree) > 0
	*s = *NewSubagentScanner()
	s.lastWalk = time.Now()
	return changed
}
