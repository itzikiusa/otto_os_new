package secrets

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
)

type FileSignature struct {
	Device  uint64 `json:"device"`
	Inode   uint64 `json:"inode"`
	Size    int64  `json:"size"`
	MtimeNS int64  `json:"mtime_ns"`
	CtimeNS int64  `json:"ctime_ns"`
}
type SourceGeneration struct {
	FormatVersion int                       `json:"format_version"`
	Files         map[string]*FileSignature `json:"files"`
}

var sourceFiles = []string{"secrets.enc", "secrets.migrate-backup.enc", "secrets.json", "secrets.json.wiping"}

func CaptureSourceGeneration(dir string) (SourceGeneration, error) {
	g := SourceGeneration{FormatVersion: 1, Files: map[string]*FileSignature{}}
	for _, name := range sourceFiles {
		st, e := os.Lstat(filepath.Join(dir, name))
		if os.IsNotExist(e) {
			g.Files[name] = nil
			continue
		}
		if e != nil {
			return g, errors.New("source secret metadata inaccessible")
		}
		if !st.Mode().IsRegular() {
			return g, errors.New("source secret state is not a regular file")
		}
		sig, e := nativeSignature(st)
		if e != nil {
			return g, e
		}
		g.Files[name] = &sig
	}
	return g, nil
}
func (g SourceGeneration) valid() bool {
	if g.FormatVersion != 1 || len(g.Files) != 4 {
		return false
	}
	for _, name := range sourceFiles {
		if _, ok := g.Files[name]; !ok {
			return false
		}
	}
	return g.Files[PlaintextFile] != nil
}
func sameGeneration(a, b SourceGeneration) bool { return reflect.DeepEqual(a, b) }
