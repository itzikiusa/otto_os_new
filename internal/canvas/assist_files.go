package canvas

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"otto/internal/agentrun"
	"otto/internal/core"
	"otto/internal/orderedjson"
	"otto/internal/serdejson"
	"strings"
	"syscall"
	"unicode/utf8"
)

var canvasSceneSlots agentrun.AssistSlots

// This is the Unix source Path::components predicate, not canonical confinement.
// Ordinary source reads/writes may follow symlinks, including final symlinks.
func confineSceneDir(root, candidate string) (string, bool) {
	if strings.HasPrefix(candidate, "/") || !utf8.ValidString(candidate) {
		return "", false
	}
	out := root
	for _, part := range strings.Split(candidate, "/") {
		switch part {
		case "", ".":
			continue
		case "..":
			return "", false
		}
		if strings.IndexByte(part, 0) >= 0 {
			return "", false
		}
		out = canvasFileJoin(out, part)
	}
	return out, true
}
func canvasFileJoin(root, part string) string { return strings.TrimRight(root, "/") + "/" + part }
func canvasIOError(err error) string {
	var no syscall.Errno
	if errors.As(err, &no) {
		text := no.Error()
		if len(text) > 0 && text[0] >= 'a' && text[0] <= 'z' {
			text = string(text[0]-32) + text[1:]
		}
		return fmt.Sprintf("%s (os error %d)", text, no)
	}
	return err.Error()
}
func writeSceneSource(path, source string) error {
	if err := os.WriteFile(path, []byte(source), 0666); err != nil {
		return core.Error{Kind: core.Internal, Detail: "write canvas source: " + canvasIOError(err)}
	}
	return nil
}
func readAgentSource(path string) (string, error) {
	f, e := os.Open(path)
	if e != nil {
		return "", core.Error{Kind: core.Internal, Detail: "open canvas source: " + canvasIOError(e)}
	}
	defer f.Close()
	raw, e := io.ReadAll(io.LimitReader(f, SceneBodyLimit+1))
	if e != nil {
		return "", core.Error{Kind: core.Internal, Detail: "read canvas source: " + canvasIOError(e)}
	}
	if len(raw) > SceneBodyLimit {
		return "", core.Error{Kind: core.PayloadTooLarge, Detail: "canvas source exceeds scene byte limit"}
	}
	if !utf8.Valid(raw) {
		return "", core.Error{Kind: core.Invalid, Detail: "canvas source must be UTF-8: " + canvasUTF8Error(raw)}
	}
	return string(raw), nil
}
func canvasUTF8Error(raw []byte) string {
	for i := 0; i < len(raw); {
		r, n := utf8.DecodeRune(raw[i:])
		if r != utf8.RuneError || n != 1 {
			i += n
			continue
		}
		tail := raw[i:]
		if !utf8.FullRune(tail) {
			return fmt.Sprintf("incomplete utf-8 byte sequence from index %d", i)
		}
		lead := tail[0]
		width := 1
		switch {
		case lead >= 0xc2 && lead <= 0xdf:
			width = 2
		case lead >= 0xe0 && lead <= 0xef:
			width = 3
		case lead >= 0xf0 && lead <= 0xf4:
			width = 4
		}
		count := 1
		for count < width && count < len(tail) {
			b := tail[count]
			valid := b >= 0x80 && b <= 0xbf
			if count == 1 {
				switch lead {
				case 0xe0:
					valid = b >= 0xa0 && b <= 0xbf
				case 0xed:
					valid = b >= 0x80 && b <= 0x9f
				case 0xf0:
					valid = b >= 0x90 && b <= 0xbf
				case 0xf4:
					valid = b >= 0x80 && b <= 0x8f
				}
			}
			if !valid {
				break
			}
			count++
		}
		return fmt.Sprintf("invalid utf-8 sequence of %d bytes from index %d", count, i)
	}
	return ""
}
func resolveSource(path, current, format string, parsed AssistResult) (string, error) {
	after, e := readAgentSource(path)
	if e != nil {
		return "", e
	}
	if strings.TrimSpace(after) != "" && strings.TrimSpace(after) != strings.TrimSpace(current) {
		return after, nil
	}
	var reply *string
	switch format {
	case "excalidraw":
		if parsed.Excalidraw != nil {
			v := string(*parsed.Excalidraw)
			reply = &v
		}
	case "d2":
		reply = parsed.D2
	default:
		reply = parsed.Mermaid
	}
	if reply != nil && strings.TrimSpace(*reply) != "" {
		if len(*reply) > SceneBodyLimit {
			return "", core.Error{Kind: core.PayloadTooLarge, Detail: "canvas source exceeds scene byte limit"}
		}
		if e = writeSceneSource(path, *reply); e != nil {
			return "", e
		}
		return *reply, nil
	}
	return current, nil
}
func decodeCanvasDoc(raw string) (any, error) {
	v, e := orderedjson.Decode([]byte(raw))
	if e != nil {
		// Source calls serde_json::from_str::<Value> directly, without the
		// path-aware Axum visitor that our shared scanner also serves.
		detail := e.Error()
		var source *serdejson.Error
		if errors.As(e, &source) {
			detail = source.Plain()
		}
		return nil, core.Error{Kind: core.Invalid, Detail: "json: " + detail}
	}
	return v, nil
}
func stoppedDocument(ctx context.Context, repo *Repo, id, dir string) (any, AssistResult, error) {
	fresh, e := repo.PortableScene(ctx, id)
	if e != nil {
		return nil, AssistResult{}, e
	}
	if fresh == nil {
		return nil, AssistResult{}, core.Error{Kind: core.NotFound, Detail: "canvas scene"}
	}
	doc, e := decodeCanvasDoc(fresh.DocJSON)
	if e != nil {
		return nil, AssistResult{}, e
	}
	format := docFormat(doc)
	source := currentSource(doc, format)
	if e = os.WriteFile(canvasFileJoin(dir, fileName(format)), []byte(source), 0666); e != nil {
		return nil, AssistResult{}, core.Error{Kind: core.Internal, Detail: "restore stopped canvas: " + canvasIOError(e)}
	}
	return doc, resultFor(format, source, "Stopped — your saved changes were preserved."), nil
}
