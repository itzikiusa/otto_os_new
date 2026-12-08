package sessiontranscripthttp

import (
	"net/http"
	"os"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/transcript"
	"path/filepath"
	"strings"
)

const InboxCap = 10 * 1024 * 1024

var inboxSchema = httpjson.Schema{Name: "InboxUploadReq", Fields: []httpjson.Field{{Name: "filename", Kind: httpjson.String, Required: true}, {Name: "mime", Kind: httpjson.String, Required: true}, {Name: "data_b64", Kind: httpjson.String, Required: true}}}

func asciiLower(s string) string {
	return strings.Map(func(c rune) rune {
		if c >= 'A' && c <= 'Z' {
			return c + 32
		}
		return c
	}, s)
}
func (h *handler) inbox(w http.ResponseWriter, r *http.Request, a auth.Context, id, filename, mime, data string) {
	session, e := h.sessionGate(r.Context(), a, id, auth.Editor)
	if e != nil {
		problem(w, r, e)
		return
	}
	mime = asciiLower(strings.TrimSpace(mime))
	if !strings.HasPrefix(mime, "image/") || strings.Count(mime, "/") != 1 || strings.Contains(mime, ";") {
		problem(w, r, core.Error{Kind: core.UnsupportedMedia, Detail: "only image/* uploads are accepted"})
		return
	}
	if len(data) > InboxCap/3*4+4 {
		problem(w, r, core.Error{Kind: core.PayloadTooLarge, Detail: "image exceeds 10 MB"})
		return
	}
	raw, e := decodeStandardBase64(strings.TrimSpace(data))
	if e != nil {
		problem(w, r, core.Error{Kind: core.Invalid, Detail: "bad base64: " + e.Error()})
		return
	}
	if len(raw) == 0 {
		problem(w, r, core.Error{Kind: core.Invalid, Detail: "empty image"})
		return
	}
	if len(raw) > InboxCap {
		problem(w, r, core.Error{Kind: core.PayloadTooLarge, Detail: "image exceeds 10 MB"})
		return
	}
	ext := "png"
	switch mime {
	case "image/jpeg", "image/jpg":
		ext = "jpg"
	case "image/gif":
		ext = "gif"
	case "image/webp":
		ext = "webp"
	case "image/svg+xml":
		ext = "svg"
	}
	stem := filepath.Base(filename)
	if stem == "." || stem == ".." || stem == "/" {
		stem = "image"
	}
	if dot := strings.LastIndexByte(stem, '.'); dot > 0 {
		stem = stem[:dot]
	}
	var safe strings.Builder
	for _, c := range stem {
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.' {
			safe.WriteRune(c)
			if safe.Len() == 60 {
				break
			}
		}
	}
	stem = safe.String()
	if stem == "" {
		stem = "image"
	}
	dir := transcript.JoinPath(h.o.DataDir, "sessions", session.ID, "inbox")
	if e = os.MkdirAll(dir, 0700); e != nil {
		problem(w, r, core.Error{Kind: core.Internal, Detail: "inbox dir: " + e.Error()})
		return
	}
	path := transcript.JoinPath(dir, core.NewID()+"-"+stem+"."+ext)
	if e = os.WriteFile(path, raw, 0600); e != nil {
		problem(w, r, core.Error{Kind: core.Internal, Detail: "write inbox image: " + e.Error()})
		return
	}
	write(w, r, 200, map[string]string{"path": path})
}
