package tailer

import (
	"bufio"
	"context"
	"io"
	"os"
	"otto/internal/transcript"
	"strings"
	"unicode/utf8"
)

type codexRecord struct {
	model, timestamp *string
	usage            *transcript.ParsedUsage
}

func parseCodexRecord(line string) *codexRecord {
	value, ok := transcript.ParseLine(line).(map[string]any)
	if !ok {
		return nil
	}
	kind, ok := value["type"].(string)
	if !ok {
		return nil
	}
	var model *string
	if kind == "turn_context" || kind == "session_meta" {
		if payload, ok := value["payload"].(map[string]any); ok {
			model = transcript.ModelName(payload["model"])
		}
	}
	usage := transcript.ParseCodexLine(line, "codex")
	if model == nil && usage == nil {
		return nil
	}
	var ts *string
	if stamp, ok := value["timestamp"].(string); ok {
		ts = &stamp
	}
	return &codexRecord{model, ts, usage}
}
func readCodexMeta(path string) *transcript.CodexMeta {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	buf := make([]byte, 64*1024)
	n, _ := f.Read(buf)
	head := transcript.LossyUTF8(buf[:n])
	line, _, _ := strings.Cut(head, "\n")
	line = strings.TrimSuffix(line, "\r")
	return transcript.ParseCodexSessionMeta(line)
}
func readCodexModel(path string, before uint64) *string {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	var model *string
	reader := bufio.NewReader(io.LimitReader(f, int64(min(before, uint64(1<<63-1)))))
	for {
		line, err := reader.ReadString('\n')
		if !utf8.ValidString(line) {
			break
		}
		if len(line) > 0 {
			if record := parseCodexRecord(line); record != nil && record.model != nil {
				model = record.model
			}
		}
		if err != nil {
			break
		}
	}
	return model
}
func readLastCodexUsage(path, model string) *transcript.ParsedUsage {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	md, err := f.Stat()
	if err != nil {
		return nil
	}
	size := md.Size()
	floor := max(int64(0), size-16*1024*1024)
	end := size
	for end > floor {
		start := max(floor, end-512*1024)
		buf := make([]byte, end-start)
		if _, err = f.ReadAt(buf, start); err != nil {
			return nil
		}
		lines := strings.Split(transcript.LossyUTF8(buf), "\n")
		for i := len(lines) - 1; i >= 0; i-- {
			if usage := transcript.ParseCodexLine(strings.TrimSuffix(lines[i], "\r"), model); usage != nil {
				return usage
			}
		}
		if start == floor {
			break
		}
		end = start + 16*1024
	}
	return nil
}
func (t *UsageTailer) tailCodex(ctx context.Context, f File) error {
	cursor := uint64(0)
	if c := t.cursors.Get(f.Path); c != nil {
		cursor = *c
	}
	if cursor == f.Size {
		return nil
	}
	meta, ok := t.meta[f.Path]
	if !ok {
		if m := readCodexMeta(f.Path); m != nil {
			meta = *m
			if model := readCodexModel(f.Path, cursor); model != nil {
				meta.Model = model
			}
			t.meta[f.Path] = meta
		}
	}
	thread := CodexThreadUUID(f.Path)
	id := thread
	if meta.SessionID != nil {
		id = *meta.SessionID
	}
	model := "codex"
	if meta.Model != nil && *meta.Model != "" {
		model = *meta.Model
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		window, err := readNew(t, f, parseCodexRecord)
		if err != nil || window == nil {
			return err
		}
		ref := t.lookup(ctx, "codex", id)
		for _, line := range window.Lines {
			r := line.Value
			if r.model != nil {
				model = *r.model
			}
			if r.usage == nil {
				continue
			}
			total := *r.usage
			total.Model = model
			t.counterDirty = true
			parsed := t.counters.Apply(id, total)
			if parsed == nil {
				continue
			}
			ids := [2]string{"external", thread}
			if ref != nil {
				ids = [2]string{ref.workspace, ref.session}
			}
			t.record(*parsed, r.timestamp, ids, "codex", nil)
		}
		meta = t.meta[f.Path]
		m := model
		meta.Model = &m
		t.meta[f.Path] = meta
		t.cursors.SetIfChanged(f.Path, window.Consumed)
		if !window.More {
			return nil
		}
		if err = t.persist(ctx); err != nil {
			return err
		}
	}
}
