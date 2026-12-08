package agentrun

import (
	"os"
	"strings"
	"time"
	"unicode/utf8"
)

func validUTF8(b []byte) bool { return utf8.Valid(b) }
func ExtractFenced(raw, lang string) (string, bool) {
	open := "```" + lang
	start := strings.Index(raw, open)
	if start < 0 {
		return "", false
	}
	after := strings.TrimPrefix(raw[start+len(open):], "\n")
	end := strings.Index(after, "```")
	if end < 0 {
		return "", false
	}
	body := strings.TrimSpace(after[:end])
	return body, body != ""
}

type FilePollKind uint8

const (
	FileUnchanged FilePollKind = iota
	FileMissing
	FileTooLarge
	FileChanged
)

type FilePoll struct {
	Kind  FilePollKind
	Bytes []byte
	Size  uint64
}
type StatGate struct {
	known    bool
	size     int64
	modified time.Time
}

func (g *StatGate) Poll(path string, capBytes uint64) FilePoll {
	meta, e := os.Stat(path)
	if e != nil {
		g.known = false
		return FilePoll{Kind: FileMissing}
	}
	if g.known && g.size == meta.Size() && g.modified.Equal(meta.ModTime()) {
		return FilePoll{Kind: FileUnchanged}
	}
	g.known = true
	g.size = meta.Size()
	g.modified = meta.ModTime()
	if uint64(meta.Size()) > capBytes {
		return FilePoll{Kind: FileTooLarge, Size: uint64(meta.Size())}
	}
	bytes, e := os.ReadFile(path)
	if e != nil {
		g.known = false
		return FilePoll{Kind: FileMissing}
	}
	return FilePoll{Kind: FileChanged, Bytes: bytes}
}
