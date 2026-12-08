package transcript

import (
	"bufio"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// Folder is an incremental conversation fold. A true Push result requires the
// caller to refold Codex from record zero after a per-file stream choice flips.
type Folder struct {
	claude *ClaudeFolder
	codex  *CodexFolder
}

func NewFolder(provider Provider, opts FoldOpts) *Folder {
	if provider == ProviderCodex {
		return &Folder{codex: NewCodexFolder(opts)}
	}
	return &Folder{claude: NewClaudeFolder(opts)}
}
func (f *Folder) Push(v any) bool {
	if f.codex != nil {
		return f.codex.Push(v)
	}
	f.claude.Push(v)
	return false
}
func (f *Folder) Seed(records []any) {
	if f.codex != nil {
		for _, v := range records {
			f.codex.Prescan(v)
		}
	}
	for _, v := range records {
		f.Push(v)
	}
}
func (f *Folder) SeedBytes(raw []byte) {
	if f.codex != nil {
		f.Seed(ParseRecords(raw))
	} else {
		ForEachRecord(raw, func(v any) { f.claude.Push(v) })
	}
}
func (f *Folder) RecordCount() uint64 {
	if f.codex != nil {
		return f.codex.RecordCount()
	}
	return f.claude.RecordCount()
}
func (f *Folder) SetSubagents(metas []SubagentMeta) {
	if f.codex != nil {
		f.codex.SetSubagents(metas)
	} else {
		f.claude.SetSubagents(metas)
	}
}
func (f *Folder) BoundedSnapshot(limit, byteLimit int) Folded {
	if f.codex != nil {
		return f.codex.BoundedSnapshot(limit, byteLimit)
	}
	return f.claude.BoundedSnapshot(limit, byteLimit)
}
func (f *Folder) Page(before *uint64, limit int, metas []SubagentMeta) Transcript {
	if f.codex != nil {
		return f.codex.Page(before, limit, metas)
	}
	return f.claude.Page(before, limit, metas)
}
func (f *Folder) Snapshot() Folded {
	if f.codex != nil {
		return f.codex.Snapshot()
	}
	return f.claude.Snapshot()
}
func (f *Folder) TurnsSince(since uint64) []Turn {
	if f.codex != nil {
		return f.codex.TurnsSince(since)
	}
	return f.claude.TurnsSince(since)
}
func (f *Folder) ToolBlock(id string) *Block {
	if f.codex != nil {
		return f.codex.ToolBlock(id)
	}
	return f.claude.ToolBlock(id)
}
func (f *Folder) Artifacts() []Artifact {
	if f.codex != nil {
		return f.codex.Artifacts()
	}
	return f.claude.Artifacts()
}

// Agy intentionally has no source conversation adapter; routes must return the
// source provider_unsupported reason. Its independent native usage parser is
// separate. Preserve this explicit source branch rather than imply a parser.
func Fold(provider Provider, records []any, opts FoldOpts) Folded {
	switch provider {
	case ProviderClaude:
		return FoldClaude(records, opts)
	case ProviderCodex:
		return FoldCodex(records, opts)
	default:
		return newFold(ProviderAgy, opts).snapshot(0)
	}
}
func FoldBytes(provider Provider, raw []byte, opts FoldOpts) Folded {
	if provider == ProviderClaude {
		c := NewClaudeFolder(opts)
		ForEachRecord(raw, c.Push)
		return c.intoFolded()
	}
	return Fold(provider, ParseRecords(raw), opts)
}
func FoldFile(provider Provider, path string, opts FoldOpts) (Folded, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return Folded{}, err
	}
	return FoldBytes(provider, raw, opts), nil
}

type FoldReadLimits struct{ InputBytes, RecordBytes, ChargeBytes uint64 }

func DefaultFoldReadLimits() FoldReadLimits {
	return FoldReadLimits{InputBytes: 128 * 1024 * 1024, RecordBytes: 16 * 1024 * 1024, ChargeBytes: 256 * 1024 * 1024}
}
func foldLimitError() error {
	return errors.New("transcript resource limit exceeded; open the provider transcript directly or select a smaller subagent transcript")
}
func FoldFileLimited(provider Provider, path string, opts FoldOpts, limits FoldReadLimits) (Folded, error) {
	file, err := os.Open(path)
	if err != nil {
		return Folded{}, err
	}
	defer file.Close()
	stat, err := file.Stat()
	if err != nil {
		return Folded{}, err
	}
	size := uint64(stat.Size())
	if size > limits.InputBytes {
		return Folded{}, foldLimitError()
	}
	folder := NewFolder(provider, opts)
	passes := 1
	if provider == ProviderCodex {
		passes = 2
	}
	for pass := 0; pass < passes; pass++ {
		if _, err := file.Seek(0, io.SeekStart); err != nil {
			return Folded{}, err
		}
		reader := bufio.NewReader(io.LimitReader(file, int64(size)))
		var charge uint64
		for {
			line, err := readBoundedLine(reader, limits.RecordBytes)
			if err != nil {
				return Folded{}, err
			}
			if len(line) == 0 || line[len(line)-1] != '\n' {
				break
			}
			text := lossyUTF8(line)
			if strings.TrimSpace(text) == "" {
				continue
			}
			lineCharge := uint64(len(line))
			if lineCharge > ^uint64(0)/4 {
				lineCharge = ^uint64(0)
			} else {
				lineCharge *= 4
			}
			charge = satAdd(satAdd(charge, lineCharge), 2048)
			if charge > limits.ChargeBytes {
				return Folded{}, foldLimitError()
			}
			record := ParseLine(text)
			if pass == 0 && passes == 2 {
				folder.codex.Prescan(record)
			} else {
				folder.Push(record)
			}
		}
	}
	return folder.intoFolded(), nil
}
func readBoundedLine(reader *bufio.Reader, limit uint64) ([]byte, error) {
	var line []byte
	for {
		fragment, err := reader.ReadSlice('\n')
		if uint64(len(fragment)) > limit || uint64(len(line)) > limit-uint64(len(fragment)) {
			return nil, foldLimitError()
		}
		line = append(line, fragment...)
		if err == bufio.ErrBufferFull {
			continue
		}
		if err != nil && err != io.EOF {
			return nil, err
		}
		return line, nil
	}
}
func ProviderForPath(path string) *Provider {
	name := filepath.Base(path)
	if !utf8.ValidString(name) || !strings.HasSuffix(name, ".jsonl") {
		return nil
	}
	provider := ProviderClaude
	if strings.HasPrefix(name, "rollout-") {
		provider = ProviderCodex
	}
	return &provider
}

const (
	PeekHead uint64 = 64 * 1024
	PeekTail uint64 = 16 * 1024
)

type Peek struct {
	ProviderSessionID, CWD, Title, FirstPrompt, StartedAt, LastActiveAt *string
	Turns                                                               *uint64
}

func PeekFile(provider Provider, path string) (Peek, error) {
	head, tail, err := ReadHeadTail(path, PeekHead, PeekTail)
	if err != nil {
		return Peek{}, err
	}
	whole := len(tail) == 0
	h := Fold(provider, head, FoldOpts{})
	var t *Folded
	if !whole {
		value := Fold(provider, tail, FoldOpts{})
		t = &value
	}
	title, last := h.Title, h.LastTS
	if t != nil {
		if t.Title != nil {
			title = t.Title
		}
		if t.LastTS != nil {
			last = t.LastTS
		}
	}
	session := h.SessionID
	if session == nil {
		session = SessionIDFromName(provider, path)
	}
	cwd := h.CWD
	if cwd == nil && t != nil {
		cwd = t.CWD
	}
	var turns *uint64
	if whole {
		turns = &h.Stats.Turns
	}
	return Peek{ProviderSessionID: session, CWD: cwd, Title: title, FirstPrompt: h.FirstPrompt, StartedAt: h.FirstTS, LastActiveAt: last, Turns: turns}, nil
}
func SessionIDFromName(provider Provider, path string) *string {
	stem := fileStem(path)
	if stem == nil {
		return nil
	}
	switch provider {
	case ProviderClaude:
		return stem
	case ProviderCodex:
		s := strings.TrimPrefix(*stem, "rollout-")
		if len(s) > 36 {
			s = s[len(s)-36:]
		}
		if !utf8.ValidString(s) {
			return nil
		}
		return &s
	default:
		return nil
	}
}

func (f *Folder) intoFolded() Folded {
	if f.codex != nil {
		return f.codex.intoFolded()
	}
	return f.claude.intoFolded()
}
