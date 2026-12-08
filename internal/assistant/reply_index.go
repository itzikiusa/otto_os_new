package assistant

import (
	"bytes"
	"os"
	"otto/internal/transcript"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

type ReplyText struct {
	ID    string
	Model *string
	Text  string
}
type ReplyIndex struct {
	provider       transcript.Provider
	path           string
	folder         *transcript.Folder
	tailer         *transcript.Tailer
	size           int64
	mtime          time.Time
	stamped        bool
	indexedRecords uint64
	recent         []ReplyText
}

func capBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	end := n
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end] + "…"
}
func replyTurnTexts(turns []transcript.Turn) []ReplyText {
	out := []ReplyText{}
	for _, t := range turns {
		if t.Role != transcript.RoleAssistant {
			continue
		}
		text := ""
		for _, b := range t.Blocks {
			if b.Kind != "text" {
				continue
			}
			md := strings.TrimSpace(b.MD)
			if md == "" {
				continue
			}
			if text != "" {
				text += "\n\n"
			}
			text += capBytes(md, max(0, MaxIndexedBytes-len(text)))
			if len(text) >= MaxIndexedBytes {
				break
			}
		}
		if text != "" {
			out = append(out, ReplyText{t.ID, cloneString(t.Model), capBytes(text, MaxIndexedBytes)})
		}
	}
	return out
}
func ReplyTexts(turns []transcript.FoldedTurn) []ReplyText {
	out := make([]transcript.Turn, 0, min(len(turns), 30))
	for _, t := range turns[max(0, len(turns)-30):] {
		out = append(out, t.Turn)
	}
	return replyTurnTexts(out)
}
func replyEqual(a, b ReplyText) bool {
	return a.ID == b.ID && sameOptional(a.Model, b.Model) && a.Text == b.Text
}

// Replies returns nil for an unchanged or unreadable file. An empty nonnil
// result means it was inspected but no changed text replies were produced.
// The index and its underlying Tailer are owned by one driver goroutine.
func (ix *ReplyIndex) Replies(provider transcript.Provider, path string) []ReplyText {
	st, e := os.Stat(path)
	if e != nil {
		return nil
	}
	same := ix.folder != nil && ix.provider == provider && transcript.PathEqual(ix.path, path)
	if same && ix.stamped && ix.size == st.Size() && ix.mtime.Equal(st.ModTime()) {
		return nil
	}
	fresh := false
	if same {
		d, e := ix.tailer.Poll()
		if e == nil && !d.Restarted {
			fresh = true
			for _, r := range d.Records {
				if ix.folder.Push(r) {
					fresh = false
					break
				}
			}
		}
	}
	if !fresh {
		b, e := os.ReadFile(path)
		if e != nil {
			return nil
		}
		ix.provider, ix.path = provider, path
		ix.folder = transcript.NewFolder(provider, transcript.FoldOpts{})
		ix.folder.Seed(transcript.ParseRecords(b))
		ix.tailer = transcript.TailerAt(path, uint64(len(b)))
		ix.tailer.PartialLine = append([]byte{}, b[bytes.LastIndexByte(b, '\n')+1:]...)
		ix.recent = nil
	}
	ix.stamped = true
	ix.size = st.Size()
	ix.mtime = st.ModTime()
	var replies []ReplyText
	if fresh {
		replies = replyTurnTexts(ix.folder.TurnsSince(ix.indexedRecords))
	} else {
		replies = ReplyTexts(ix.folder.BoundedSnapshot(30, int(^uint(0)>>1)).Turns)
	}
	ix.indexedRecords = ix.folder.RecordCount()
	changed := []ReplyText{}
	for _, r := range replies {
		if slices.ContainsFunc(ix.recent, func(v ReplyText) bool { return replyEqual(v, r) }) {
			continue
		}
		ix.recent = slices.DeleteFunc(ix.recent, func(v ReplyText) bool { return v.ID == r.ID })
		ix.recent = append(ix.recent, r)
		if len(ix.recent) > 30 {
			ix.recent = ix.recent[len(ix.recent)-30:]
		}
		changed = append(changed, r)
	}
	return changed
}
