package contextengine

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"unicode/utf8"

	"otto/internal/fsidentity"
	"otto/internal/rustutf8"
	"otto/internal/serdejson"
	"otto/internal/transcript"
)

const Start = "<!-- OTTO:START -->"
const End = "<!-- OTTO:END -->"

func MergeOttoRegion(existing, block string) string {
	region := Start + "\n" + block + "\n" + End
	start, end := strings.Index(existing, Start), strings.Index(existing, End)
	if start >= 0 && end > start {
		return existing[:start] + region + existing[end+len(End):]
	}
	if existing == "" {
		return region
	}
	if strings.HasSuffix(existing, "\n") {
		return existing + "\n" + region
	}
	return existing + "\n\n" + region
}
func pretty(value any) string {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	_ = enc.Encode(value)
	return strings.TrimSuffix(b.String(), "\n")
}
func manifest(names []string) string {
	if names == nil {
		names = []string{}
	}
	return pretty(struct {
		Skills []string `json:"skills"`
	}{names})
}
func ReadManifestChecked(dir string) ([]string, error) {
	path := transcript.JoinPath(dir, ".otto-managed.json")
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return []string{}, nil
	}
	if err != nil {
		return nil, err
	}
	if !utf8.Valid(raw) {
		return nil, invalidData("stream did not contain valid UTF-8")
	}
	schema := serdejson.Schema{Name: "Manifest", Fields: []serdejson.Field{{Name: "skills", Kind: serdejson.Array, Required: true, Element: &serdejson.Field{Kind: serdejson.String}}}}
	fields, parseErr := serdejson.Parse(raw, schema)
	if parseErr != nil {
		return nil, invalidData(fmt.Sprintf("malformed %s (%s); fix or delete it to let Otto manage skills there", rustutf8.Lossy([]byte(path)), parseErr))
	}
	var out []string
	err = json.Unmarshal(fields["skills"], &out)
	return out, err
}
func ReadManifest(dir string) []string {
	out, err := ReadManifestChecked(dir)
	if err != nil {
		return []string{}
	}
	return out
}
func WriteManifest(dir string, names []string) error {
	if err := os.MkdirAll(dir, 0777); err != nil {
		return err
	}
	tmp := transcript.JoinPath(dir, fmt.Sprintf(".otto-managed.json.%d.tmp", os.Getpid()))
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0666)
	if err != nil {
		return err
	}
	defer os.Remove(tmp)
	if _, err = f.WriteString(manifest(names)); err != nil {
		f.Close()
		return err
	}
	if err = fsidentity.SyncAll(int(f.Fd())); err != nil {
		f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, transcript.JoinPath(dir, ".otto-managed.json"))
}
