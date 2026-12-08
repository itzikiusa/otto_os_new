package libraryhttp

import (
	"net/http"
	"sort"
	"strings"
	"unicode/utf8"

	"otto/internal/contextengine"
	"otto/internal/transcript"
)

type providerInfo struct {
	Provider    string `json:"provider"`
	Name        string `json:"name"`
	Category    string `json:"category"`
	Description string `json:"description"`
}
type providerContent struct {
	Provider    string                    `json:"provider"`
	Name        string                    `json:"name"`
	Category    string                    `json:"category"`
	Description string                    `json:"description"`
	Body        string                    `json:"body"`
	Files       []contextengine.SkillFile `json:"files"`
}

func (h *handler) env(k string) (string, bool) {
	v, ok := h.o.Env(k)
	return v, ok && v != "" && utf8.ValidString(v)
}
func (h *handler) providerLibrary(provider string) *contextengine.Library {
	if provider != "claude" && provider != "codex" && provider != "agy" {
		return nil
	}
	home, ok := h.env("HOME")
	if !ok {
		return nil
	}
	codex := ""
	if provider == "codex" {
		codex, _ = h.env("CODEX_HOME")
	}
	root, ok := contextengine.ProviderSkillRoot(home, codex, provider)
	if !ok {
		return nil
	}
	base := transcript.ParentPath(root)
	if base == nil {
		return nil
	}
	return contextengine.NewLibrary(*base)
}
func category(s contextengine.Skill) string {
	if s.Category == "" {
		return "provider"
	}
	return s.Category
}
func (h *handler) provider(w http.ResponseWriter, r *http.Request, rt route) {
	if rt.name == "" {
		out := []providerInfo{}
		for _, provider := range []string{"claude", "codex", "agy"} {
			lib := h.providerLibrary(provider)
			if lib == nil {
				continue
			}
			for _, s := range lib.ListSkills() {
				out = append(out, providerInfo{provider, s.Name, category(s), s.Description})
			}
		}
		sort.Slice(out, func(i, j int) bool {
			if out[i].Provider != out[j].Provider {
				return out[i].Provider < out[j].Provider
			}
			return out[i].Name < out[j].Name
		})
		write(w, r, 200, out)
		return
	}
	var path *string
	if rt.kind == "provider-file" {
		v, ok := query(w, r, "path", true)
		if !ok {
			return
		}
		path = v
	}
	lib := h.providerLibrary(rt.provider)
	if path != nil {
		if lib != nil {
			content, binary, ok := lib.ReadSkillFile(rt.name, strings.TrimSpace(*path))
			if ok {
				write(w, r, 200, fileContent{*path, content, binary})
				return
			}
		}
		problem(w, r, notFound("file '"+*path+"' in provider skill '"+rt.provider+"/"+rt.name+"'"))
		return
	}
	if lib != nil {
		if s := lib.GetSkill(rt.name); s != nil {
			write(w, r, 200, providerContent{rt.provider, s.Name, category(*s), s.Description, s.Body, lib.ListSkillFiles(rt.name)})
			return
		}
	}
	problem(w, r, notFound("provider skill '"+rt.provider+"/"+rt.name+"'"))
}
func (h *handler) providerDirs() []string {
	return contextengine.ProviderSkillDirs(h.o.Env, h.o.TempDir)
}

// Source install and uninstall share the same process-wide manifest lock.
func (h *handler) uninstall(name string) error {
	return contextengine.UninstallUserSkillsFromDirs(h.providerDirs(), name)
}
