package aws

import (
	"fmt"
	"os"
	"otto/internal/chronotime"
	"otto/internal/core"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"
)

const S3PreviewDefault uint64 = 64 * 1024
const S3PreviewCap uint64 = 1024 * 1024
const S3DownloadCap uint64 = 2 * 1024 * 1024 * 1024
const S3InlinePreviewCap uint64 = 25 * 1024 * 1024
const S3UploadCap uint64 = 5 * 1024 * 1024 * 1024
const S3UploadTimeout = time.Hour

type S3Bucket struct {
	Name         string  `json:"name"`
	CreationDate *string `json:"creation_date"`
	Region       *string `json:"region,omitempty"`
}
type S3BucketsResponse struct {
	Buckets   []S3Bucket `json:"buckets"`
	NextToken *string    `json:"next_token,omitempty"`
}
type S3BucketsQuery struct {
	Region *string `json:"region"`
	Token  *string `json:"token"`
	Max    *uint32 `json:"max"`
}
type S3Object struct {
	Key          string  `json:"key"`
	Size         uint64  `json:"size"`
	LastModified *string `json:"last_modified"`
	StorageClass *string `json:"storage_class"`
	ETag         *string `json:"etag"`
}
type S3ObjectsResponse struct {
	Prefixes    []string   `json:"prefixes"`
	Objects     []S3Object `json:"objects"`
	NextToken   *string    `json:"next_token,omitempty"`
	IsTruncated bool       `json:"is_truncated"`
}
type S3Head struct {
	Key          string  `json:"key"`
	Size         uint64  `json:"size"`
	ContentType  *string `json:"content_type"`
	LastModified *string `json:"last_modified"`
	ETag         *string `json:"etag"`
	Metadata     any     `json:"metadata"`
	StorageClass *string `json:"storage_class"`
}
type S3PreviewType string

const (
	S3Text   S3PreviewType = "text"
	S3Image  S3PreviewType = "image"
	S3PDF    S3PreviewType = "pdf"
	S3Binary S3PreviewType = "binary"
)

type S3Preview struct {
	Text        *string       `json:"text,omitempty"`
	Truncated   bool          `json:"truncated"`
	ContentType *string       `json:"content_type"`
	Binary      bool          `json:"binary,omitempty"`
	Kind        S3PreviewType `json:"kind"`
	Size        *uint64       `json:"size,omitempty"`
}
type S3ObjectsQuery struct {
	Prefix *string `json:"prefix"`
	Token  *string `json:"token"`
	Max    *uint32 `json:"max"`
	Region *string `json:"region"`
}
type S3KeyQuery struct {
	Key      string  `json:"key"`
	MaxBytes *uint64 `json:"max_bytes"`
	Region   *string `json:"region"`
	Inline   *bool   `json:"inline"`
}
type S3PresignRequest struct {
	Key       string  `json:"key"`
	ExpiresIn *uint64 `json:"expires_in"`
}
type S3PresignResponse struct {
	URL       string          `json:"url"`
	ExpiresAt chronotime.Time `json:"expires_at"`
	Warning   *string         `json:"warning,omitempty"`
}
type S3UploadResponse struct {
	Key  string `json:"key"`
	Size uint64 `json:"size"`
}

func NormalizeS3Buckets(v any) []S3Bucket {
	out := []S3Bucket{}
	for _, b := range array(mapField(v, "Buckets")) {
		if name, ok := text(b, "Name"); ok {
			out = append(out, S3Bucket{name, stringPtr(b, "CreationDate"), stringPtr(b, "BucketRegion")})
		}
	}
	return out
}
func unquoteETag(v any) *string {
	if e, ok := v.(string); ok {
		s := strings.Trim(e, "\"")
		return &s
	}
	return nil
}
func NormalizeS3Objects(v any, prefix string) S3ObjectsResponse {
	prefixes := []string{}
	for _, p := range array(mapField(v, "CommonPrefixes")) {
		if p, ok := text(p, "Prefix"); ok {
			prefixes = append(prefixes, p)
		}
	}
	objects := []S3Object{}
	for _, o := range array(mapField(v, "Contents")) {
		key, ok := text(o, "Key")
		if !ok || prefix != "" && key == prefix {
			continue
		}
		objects = append(objects, S3Object{key, u64Default(mapField(o, "Size")), stringPtr(o, "LastModified"), stringPtr(o, "StorageClass"), unquoteETag(mapField(o, "ETag"))})
	}
	next := stringPtr(v, "NextToken")
	if next == nil {
		next = stringPtr(v, "NextContinuationToken")
	}
	truncated, _ := mapField(v, "IsTruncated").(bool)
	return S3ObjectsResponse{prefixes, objects, next, next != nil || truncated}
}
func NormalizeS3Head(key string, v any) S3Head {
	metadata := any(map[string]any{})
	if obj, ok := v.(map[string]any); ok {
		if m, ok := obj["Metadata"]; ok {
			metadata = m
		}
	}
	return S3Head{key, u64Default(mapField(v, "ContentLength")), stringPtr(v, "ContentType"), stringPtr(v, "LastModified"), unquoteETag(mapField(v, "ETag")), metadata, stringPtr(v, "StorageClass")}
}
func mimeBase(ct *string) string {
	if ct == nil {
		return ""
	}
	base, _, _ := strings.Cut(*ct, ";")
	return strings.ToLower(strings.TrimSpace(base))
}
func keyExt(key string) string {
	parts := strings.Split(key, ".")
	return strings.ToLower(parts[len(parts)-1])
}
func genericMIME(ct string) bool {
	return ct == "" || ct == "application/octet-stream" || ct == "binary/octet-stream"
}
func S3IsText(ct *string, key string) bool {
	base := mimeBase(ct)
	if strings.HasPrefix(base, "text/") {
		return true
	}
	switch base {
	case "application/json", "application/x-ndjson", "application/jsonl", "application/xml", "application/yaml", "application/x-yaml", "application/csv", "application/javascript", "application/x-sh", "application/sql", "application/toml":
		return true
	}
	if genericMIME(base) {
		switch keyExt(key) {
		case "txt", "log", "json", "jsonl", "ndjson", "csv", "tsv", "yaml", "yml", "xml", "md", "html", "htm", "sql", "sh", "toml", "ini", "conf", "cfg", "env", "properties", "js", "ts", "py", "rb", "go", "rs":
			return true
		}
	}
	return false
}
func S3PreviewKind(ct *string, key string) S3PreviewType {
	base := mimeBase(ct)
	if strings.HasPrefix(base, "image/") {
		return S3Image
	}
	if base == "application/pdf" {
		return S3PDF
	}
	if genericMIME(base) {
		switch keyExt(key) {
		case "png", "jpg", "jpeg", "gif", "webp", "svg", "bmp", "ico", "avif":
			return S3Image
		case "pdf":
			return S3PDF
		}
	}
	return S3Binary
}
func S3InlineContentType(ct *string, key string) string {
	base := ""
	if ct != nil {
		base = strings.TrimSpace(*ct)
	}
	if !genericMIME(strings.ToLower(base)) {
		return base
	}
	switch keyExt(key) {
	case "png":
		return "image/png"
	case "jpg", "jpeg":
		return "image/jpeg"
	case "gif":
		return "image/gif"
	case "webp":
		return "image/webp"
	case "svg":
		return "image/svg+xml"
	case "bmp":
		return "image/bmp"
	case "ico":
		return "image/x-icon"
	case "avif":
		return "image/avif"
	case "pdf":
		return "application/pdf"
	}
	return "application/octet-stream"
}
func S3PreviewBytes(bytes []byte, ct *string, total *uint64, key string) S3Preview {
	if !S3IsText(ct, key) || strings.IndexByte(string(bytes), 0) >= 0 {
		return S3Preview{ContentType: ct, Binary: true, Kind: S3PreviewKind(ct, key), Size: total}
	}
	s := lossyUTF8(bytes)
	truncated := total != nil && *total > uint64(len(bytes))
	return S3Preview{Text: &s, ContentType: ct, Truncated: truncated, Kind: S3Text, Size: total}
}
func ValidateS3Key(key string) error {
	if key == "" || len(key) > 1024 {
		return invalid("key must be 1..1024 chars")
	}
	if strings.ContainsFunc(key, unicode.IsControl) {
		return invalid("key contains control characters")
	}
	return nil
}
func ValidateS3Bucket(bucket string) error {
	valid := len(bucket) >= 3 && len(bucket) <= 63
	for _, c := range bucket {
		valid = valid && (c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '.')
	}
	if !valid {
		return invalid(fmt.Sprintf("invalid bucket name '%s'", bucket))
	}
	return nil
}
func OwnedDir(dataDir, subdir string) (string, error) {
	if strings.ContainsAny(subdir, "/\\") || subdir == ".." {
		return "", core.Error{Kind: core.Internal, Detail: "invalid owned directory"}
	}
	dir := filepath.Join(dataDir, subdir)
	if e := os.MkdirAll(dir, 0700); e != nil {
		return "", internal(e)
	}
	_ = os.Chmod(dir, 0700)
	return dir, nil
}
func OwnedFile(dir, stem, ext string) (string, error) {
	valid := len(stem) == 26 && len(ext) <= 8
	for _, c := range []byte(stem) {
		valid = valid && (c >= '0' && c <= '9' || c >= 'A' && c <= 'Z' && !strings.ContainsRune("ILOU", rune(c)))
	}
	for _, c := range []byte(ext) {
		valid = valid && (c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9')
	}
	if !valid {
		return "", core.Error{Kind: core.Internal, Detail: "refusing non-ULID owned file name"}
	}
	leaf := stem
	if ext != "" {
		leaf += "." + ext
	}
	if strings.Contains(dir, "..") {
		return "", core.Error{Kind: core.Internal, Detail: "owned file path contains '..'"}
	}
	path := filepath.Join(dir, leaf)
	if filepath.Dir(path) != filepath.Clean(dir) || filepath.Base(path) != leaf {
		return "", core.Error{Kind: core.Internal, Detail: "owned file escaped its directory"}
	}
	return path, nil
}

type S3RangedMeta struct {
	ContentType   *string
	ContentLength *uint64
	ContentRange  *string
}

func (m S3RangedMeta) TotalSize() *uint64 {
	if m.ContentRange != nil {
		parts := strings.Split(*m.ContentRange, "/")
		s := strings.TrimSpace(parts[len(parts)-1])
		if strings.HasPrefix(s, "+") {
			s = s[1:]
		}
		if n, e := strconv.ParseUint(s, 10, 64); e == nil {
			return &n
		}
	}
	return m.ContentLength
}
func PresignSeconds(requested *uint64) uint64 {
	n := uint64(3600)
	if requested != nil {
		n = *requested
	}
	if n < 1 {
		n = 1
	}
	if n > 604800 {
		n = 604800
	}
	return n
}
