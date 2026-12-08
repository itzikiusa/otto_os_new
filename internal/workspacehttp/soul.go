package workspacehttp

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"unicode/utf8"

	"otto/internal/auth"
	"otto/internal/httpjson"
)

type SoulLibrary interface {
	DefaultSoul() *string
	SetDefaultSoul(string) error
}
type DefaultSoulOptions struct {
	Options
	Library SoulLibrary
}
type soulHandler struct {
	base    *handler
	library SoulLibrary
}

func NewDefaultSoul(o DefaultSoulOptions) (http.Handler, error) {
	base, e := prepare(o.Options, false)
	if e != nil {
		return nil, e
	}
	if o.Library == nil {
		return nil, errors.New("workspacehttp: actual soul library is required")
	}
	return &soulHandler{&handler{base}, o.Library}, nil
}
func (h *soulHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	const path = "/api/v1/library/default-soul"
	if r.URL.EscapedPath() != path {
		w.WriteHeader(404)
		return
	}
	if r.Method != "GET" && r.Method != "HEAD" && r.Method != "PUT" {
		w.Header().Set("Allow", "GET,HEAD,PUT")
		w.WriteHeader(405)
		return
	}
	a, ok := h.base.admit(w, r, path)
	if !ok {
		return
	}
	if r.Method == "PUT" {
		fields, ok := httpjson.Decode(w, r, httpjson.Schema{Name: "GlobalSoulReq", Fields: []httpjson.Field{{Name: "name", Kind: httpjson.String, Required: true}}})
		if !ok {
			return
		}
		if !auth.RootAuthority(r.Context(), a.EffectiveUser) {
			if a.EffectiveUser.IsRoot {
				problem(w, r, auth.RootRefusal(r.Context()))
			} else {
				problem(w, r, forbidden("library writes require root"))
			}
			return
		}
		if e := h.library.SetDefaultSoul(*httpjson.StringField(fields, "name")); e != nil {
			problem(w, r, invalid("set default soul: "+e.Error()))
			return
		}
	}
	write(w, r, 200, struct {
		Name *string `json:"name"`
	}{h.library.DefaultSoul()})
}

// SoulStore ports only the fixed global-default pointer; it is not a complete
// skills library. An explicit root prevents accidental user-profile access.
type SoulStore struct{ root string }

func NewSoulStore(root string) *SoulStore { return &SoulStore{root: root} }
func (s *SoulStore) DefaultSoul() *string {
	raw, e := os.ReadFile(filepath.Join(s.root, "default-soul.txt"))
	if e != nil || !utf8.Valid(raw) {
		return nil
	}
	v := strings.TrimSpace(string(raw))
	if v == "" {
		return nil
	}
	return &v
}

var soulSequence atomic.Uint64

func (s *SoulStore) SetDefaultSoul(name string) error {
	if e := os.MkdirAll(s.root, 0777); e != nil {
		return e
	}
	target := filepath.Join(s.root, "default-soul.txt")
	if stat, e := os.Lstat(target); e == nil && stat.Mode()&os.ModeSymlink != 0 {
		target, e = filepath.EvalSymlinks(target)
		if e != nil {
			return e
		}
	}
	dir := filepath.Dir(target)
	tmp := filepath.Join(dir, fmt.Sprintf(".%s.otto-tmp-%d-%d", filepath.Base(target), os.Getpid(), soulSequence.Add(1)-1))
	f, e := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0666)
	if e != nil {
		return e
	}
	defer os.Remove(tmp)
	if _, e = f.WriteString(strings.TrimSpace(name)); e != nil {
		f.Close()
		return e
	}
	if stat, e := os.Stat(target); e == nil {
		_ = f.Chmod(stat.Mode().Perm())
	}
	if e = f.Sync(); e != nil {
		f.Close()
		return e
	}
	if e = f.Close(); e != nil {
		return e
	}
	if e = os.Rename(tmp, target); e != nil {
		return e
	}
	if d, e := os.Open(dir); e == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}
