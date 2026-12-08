package transcript

import (
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"os"
	"strings"
)

var ImageExtensions = []string{"png", "jpg", "gif", "webp"}

type ImageStore struct{ dir string }

func NewImageStore(dir string) *ImageStore { return &ImageStore{dir: dir} }
func (s *ImageStore) Dir() string          { return s.dir }
func ImageID(base64Text string) string {
	sum := sha1.Sum([]byte(base64Text))
	return hex.EncodeToString(sum[:])
}
func ImageExtension(mediaType string) string {
	switch mediaType {
	case "image/jpeg", "image/jpg":
		return "jpg"
	case "image/gif":
		return "gif"
	case "image/webp":
		return "webp"
	}
	return "png"
}
func (s *ImageStore) Put(mediaType, data string) string {
	id := ImageID(data)
	path := JoinPath(s.dir, id+"."+ImageExtension(mediaType))
	if stat, err := os.Stat(path); err == nil && stat.Mode().IsRegular() {
		return id
	}
	trimmed := strings.TrimSpace(data)
	if strings.ContainsAny(trimmed, "\r\n") {
		return id
	}
	raw, err := base64.StdEncoding.Strict().DecodeString(trimmed)
	if err != nil {
		return id
	}
	if os.MkdirAll(s.dir, 0700) != nil {
		return id
	}
	tmp := JoinPath(s.dir, id+".tmp")
	if os.WriteFile(tmp, raw, 0600) == nil {
		_ = os.Rename(tmp, path)
	}
	return id
}
func (s *ImageStore) Find(id string) (string, string, bool) {
	if id == "" {
		return "", "", false
	}
	for _, c := range id {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
			return "", "", false
		}
	}
	for _, ext := range ImageExtensions {
		path := JoinPath(s.dir, id+"."+ext)
		if stat, err := os.Stat(path); err == nil && stat.Mode().IsRegular() {
			mime := "image/png"
			switch ext {
			case "jpg":
				mime = "image/jpeg"
			case "gif":
				mime = "image/gif"
			case "webp":
				mime = "image/webp"
			}
			return path, mime, true
		}
	}
	return "", "", false
}
