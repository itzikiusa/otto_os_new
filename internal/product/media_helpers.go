package product

import (
	"bytes"
	"fmt"
	"os"
	"otto/internal/core"
	"otto/internal/designhall"
	"otto/internal/sourcebase64"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"
)

const AttachmentMaxRawBytes = 25 * 1024 * 1024
const AttachmentMaxEventContent = 4 * 1024 * 1024
const AttachmentRoot = "product/attachments"
const AttachmentCSP = "sandbox; default-src 'none'; img-src data:; style-src 'unsafe-inline'"

func AttachmentAllowedMIME(mime string) bool {
	switch mime {
	case "image/png", "image/jpeg", "image/gif", "image/webp", "image/svg+xml", "application/pdf", "text/html", "text/plain", "text/markdown", "text/vnd.mermaid", "application/vnd.excalidraw+json", "application/vnd.otto.scene3d+json", "model/gltf-binary", "model/gltf+json":
		return true
	}
	return false
}
func AttachmentSniffOK(mime string, b []byte) bool {
	switch mime {
	case "image/png":
		return bytes.HasPrefix(b, []byte{0x89, 0x50, 0x4e, 0x47, 0xd, 0xa, 0x1a, 0xa})
	case "image/jpeg":
		return bytes.HasPrefix(b, []byte{0xff, 0xd8, 0xff})
	case "image/gif":
		return bytes.HasPrefix(b, []byte("GIF87a")) || bytes.HasPrefix(b, []byte("GIF89a"))
	case "image/webp":
		return len(b) >= 12 && string(b[:4]) == "RIFF" && string(b[8:12]) == "WEBP"
	case "application/pdf":
		return bytes.HasPrefix(b, []byte("%PDF-"))
	case "model/gltf-binary":
		return len(b) >= 12 && string(b[:4]) == "glTF"
	case "image/svg+xml", "text/html", "text/plain", "text/markdown", "text/vnd.mermaid":
		return utf8.Valid(b)
	case "application/vnd.excalidraw+json", "application/vnd.otto.scene3d+json", "model/gltf+json":
		trimmed := bytes.TrimLeftFunc(b, unicode.IsSpace)
		return utf8.Valid(b) && len(trimmed) > 0 && trimmed[0] == '{'

	}
	return false
}
func AttachmentExtension(mime string) string {
	switch mime {
	case "image/png":
		return ".png"
	case "image/jpeg":
		return ".jpg"
	case "image/gif":
		return ".gif"
	case "image/webp":
		return ".webp"
	case "image/svg+xml":
		return ".svg"
	case "application/pdf":
		return ".pdf"
	case "text/html":
		return ".html"
	case "text/markdown":
		return ".md"
	case "text/vnd.mermaid":
		return ".mmd"
	case "application/vnd.excalidraw+json":
		return ".excalidraw"
	case "application/vnd.otto.scene3d+json":
		return ".json"
	case "model/gltf-binary":
		return ".glb"
	case "model/gltf+json":
		return ".gltf"
	}
	return ".bin"
}
func AttachmentEventContent(mime string, b []byte) *string {
	if len(b) > AttachmentMaxEventContent {
		return nil
	}
	_, text := DesignFormatFromMIME(mime)
	if mime == "text/plain" || mime == "text/markdown" || mime == "image/svg+xml" || mime == "model/gltf+json" {
		text = true
	}
	if text && utf8.Valid(b) {
		s := string(b)
		return &s
	}
	return nil
}
func AttachmentDefaultKind(mime string) string {
	if strings.HasPrefix(mime, "image/") {
		return "image"
	}
	switch mime {
	case "application/vnd.excalidraw+json", "application/vnd.otto.scene3d+json", "model/gltf-binary", "model/gltf+json":
		return "design"
	}
	return "file"
}
func AttachmentFilename(name string) string {
	trimmed := strings.TrimSpace(name)
	i := strings.LastIndexAny(trimmed, "/\\")
	base := strings.TrimSpace(trimmed[i+1:])
	if base == "" || base == "." || base == ".." {
		return "attachment"
	}
	return base
}
func AttachmentNeedsCSPSandbox(mime string) bool {
	m := strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' {
			return r + 32
		}
		return r
	}, strings.TrimSpace(strings.SplitN(mime, ";", 2)[0]))
	switch m {
	case "image/png", "image/jpeg", "image/jpg", "image/gif", "image/webp", "image/avif", "application/pdf":
		return false
	}
	return !strings.HasPrefix(m, "audio/") && !strings.HasPrefix(m, "video/")
}
func AttachmentDecodeContent(mime, encoded string) ([]byte, error) {
	invalid := func(s string) error { return core.Error{Kind: core.Invalid, Detail: s} }
	if !AttachmentAllowedMIME(mime) {
		return nil, invalid("attachment type " + mime + " is not editable")
	}
	b, e := sourcebase64.DecodeStandard(strings.TrimSpace(encoded))
	if e != nil {
		return nil, invalid("invalid base64: " + e.Error())
	}
	if len(b) == 0 {
		return nil, invalid("empty content")
	}
	if len(b) > AttachmentMaxRawBytes {
		return nil, invalid(fmt.Sprintf("content exceeds %d MB cap", AttachmentMaxRawBytes/(1024*1024)))
	}
	if !AttachmentSniffOK(mime, b) {
		return nil, invalid("content does not match the attachment's type")
	}
	if mime == DesignScene3D.MIME() {
		if _, e := designhall.ParseScene3D(b); e != nil {
			return nil, e
		}
	}
	return b, nil
}

// canonicalAttachmentPath follows canonicalize_lexical: resolve the longest
// existing prefix first, then fold the remaining path components. Cleaning the
// complete input before resolving symlinks would change parent semantics.
func canonicalAttachmentPath(path string) (string, bool) {
	if path == "" {
		return "", false
	}
	if !filepath.IsAbs(path) {
		cwd, e := os.Getwd()
		if e != nil {
			return "", false
		}
		path = cwd + "/" + path
	}
	type segment struct {
		name   string
		parent bool
	}
	tail := []segment{}
	existing := path
	for {
		if c, e := filepath.EvalSymlinks(existing); e == nil {
			for i := len(tail) - 1; i >= 0; i-- {
				if tail[i].parent {
					c = filepath.Dir(c)
				} else {
					c = filepath.Join(c, tail[i].name)
				}
			}
			return c, true
		}
		existing = strings.TrimRight(existing, "/")
		if existing == "" {
			return "", false
		}
		i := strings.LastIndexByte(existing, '/')
		if i < 0 {
			return "", false
		}
		name := existing[i+1:]
		switch name {
		case "..":
			tail = append(tail, segment{parent: true})
		case ".":
		default:
			tail = append(tail, segment{name: name})
		}
		existing = existing[:i]
		if existing == "" {
			existing = "/"
		}
	}
}
func AttachmentPathWithin(root, candidate string) bool {
	r, ok := canonicalAttachmentPath(root)
	if !ok {
		return false
	}
	c, ok := canonicalAttachmentPath(candidate)
	if !ok {
		return false
	}
	rel, e := filepath.Rel(r, c)
	return e == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}
