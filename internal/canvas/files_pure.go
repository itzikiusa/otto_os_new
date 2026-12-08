package canvas

import (
	"crypto/sha256"
	"encoding/hex"
	"otto/internal/orderedjson"
	"sort"
	"strings"
)

const FileRefPrefix = "otto-canvas-file:"

type externalFile struct {
	SHA256  string `json:"sha256"`
	MIME    string `json:"mime"`
	DataURL string `json:"data_url"`
}
type externalizedDocument struct {
	Doc    string
	Format *string
	Files  []externalFile
	Refs   []string
}

func hasInlineFiles(doc string) bool {
	for rest := doc; ; {
		i := strings.Index(rest, "dataURL")
		if i < 0 {
			return false
		}
		rest = rest[i+len("dataURL"):]
		if strings.HasPrefix(strings.TrimLeft(rest, "\\\": "), "data:") {
			return true
		}
	}
}
func scanRefs(doc string) []string {
	set := map[string]bool{}
	for rest := doc; ; {
		i := strings.Index(rest, FileRefPrefix)
		if i < 0 {
			break
		}
		rest = rest[i+len(FileRefPrefix):]
		if len(rest) < 64 {
			continue
		}
		digest := rest[:64]
		valid := true
		for i := 0; i < len(digest); i++ {
			b := digest[i]
			if !(b >= '0' && b <= '9' || b >= 'a' && b <= 'f' || b >= 'A' && b <= 'F') {
				valid = false
				break
			}
		}
		if valid {
			set[digest] = true
		}
	}
	refs := make([]string, 0, len(set))
	for sha := range set {
		refs = append(refs, sha)
	}
	sort.Strings(refs)
	return refs
}

// externalizeFiles is the pure source transform. The DAO's future prepare_doc
// gate must call hasInlineFiles first to retain the common no-parse fast path.
func externalizeFiles(doc string) externalizedDocument {
	unchanged := func(format *string) externalizedDocument {
		return externalizedDocument{Doc: doc, Format: format, Files: []externalFile{}, Refs: scanRefs(doc)}
	}
	value, err := orderedjson.Decode([]byte(doc))
	if err != nil {
		return unchanged(nil)
	}
	var format *string
	if f, ok := canvasValue(value, "format").(string); ok {
		format = &f
	}
	if format == nil || *format != "excalidraw" {
		return unchanged(format)
	}
	source, ok := canvasValue(value, "source").(string)
	if !ok {
		return unchanged(format)
	}
	inner, err := orderedjson.Decode([]byte(source))
	if err != nil {
		return unchanged(format)
	}
	files := []externalFile{}
	if entries, ok := canvasValue(inner, "files").(*orderedjson.Object); ok {
		entries.Range(func(_ string, entry any) bool {
			obj, ok := entry.(*orderedjson.Object)
			if !ok {
				return true
			}
			url, ok := canvasValue(obj, "dataURL").(string)
			if !ok || strings.HasPrefix(url, FileRefPrefix) {
				return true
			}
			digest := sha256.Sum256([]byte(url))
			sha := hex.EncodeToString(digest[:])
			mime, _ := canvasValue(obj, "mimeType").(string)
			files = append(files, externalFile{SHA256: sha, MIME: mime, DataURL: url})
			obj.Set("dataURL", FileRefPrefix+sha)
			return true
		})
	}
	if len(files) == 0 {
		return unchanged(format)
	}
	raw, err := orderedjson.Marshal(inner)
	if err != nil {
		return unchanged(format)
	}
	outer := value.(*orderedjson.Object)
	outer.Set("source", string(raw))
	raw, err = orderedjson.Marshal(outer)
	if err != nil {
		return unchanged(format)
	}
	result := string(raw)
	return externalizedDocument{Doc: result, Format: format, Files: files, Refs: scanRefs(result)}
}
func rehydrateFiles(doc string, files map[string]string) string {
	value, err := orderedjson.Decode([]byte(doc))
	if err != nil {
		return doc
	}
	source, ok := canvasValue(value, "source").(string)
	if !ok {
		return doc
	}
	inner, err := orderedjson.Decode([]byte(source))
	if err != nil {
		return doc
	}
	if entries, ok := canvasValue(inner, "files").(*orderedjson.Object); ok {
		entries.Range(func(_ string, entry any) bool {
			obj, ok := entry.(*orderedjson.Object)
			if !ok {
				return true
			}
			url, ok := canvasValue(obj, "dataURL").(string)
			if !ok || !strings.HasPrefix(url, FileRefPrefix) {
				return true
			}
			if data, found := files[strings.TrimPrefix(url, FileRefPrefix)]; found {
				obj.Set("dataURL", data)
			}
			return true
		})
	}
	raw, err := orderedjson.Marshal(inner)
	if err != nil {
		return doc
	}
	outer := value.(*orderedjson.Object)
	outer.Set("source", string(raw))
	raw, err = orderedjson.Marshal(outer)
	if err != nil {
		return doc
	}
	return string(raw)
}
