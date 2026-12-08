package skilleval

import (
	"context"
	"os"
	"otto/internal/auth"
	"otto/internal/contextengine"
	"otto/internal/identity"
	"otto/internal/skillevalcore"
	"otto/internal/skillmodel"
	"otto/internal/transcript"
	"strings"
	"unicode/utf8"
)

func parseFrontmatterDescription(body string) string {
	lines := strings.Split(body, "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != "---" {
		return ""
	}
	for _, line := range lines[1:] {
		t := strings.TrimSpace(line)
		if t == "---" {
			break
		}
		if rest, ok := strings.CutPrefix(t, "description:"); ok {
			v := strings.TrimSpace(rest)
			if len(v) >= 2 && ((v[0] == '"' && v[len(v)-1] == '"') || (v[0] == '\'' && v[len(v)-1] == '\'')) {
				v = v[1 : len(v)-1]
			}
			runes := []rune(v)
			if len(runes) > 200 {
				runes = runes[:200]
			}
			return string(runes)
		}
	}
	return ""
}
func providerSkillSources(home, codex string) []skillmodel.SkillSourceInfo {
	out := []skillmodel.SkillSourceInfo{}
	for _, provider := range []string{"claude", "codex", "agy"} {
		dir, ok := contextengine.ProviderSkillRoot(home, codex, provider)
		if !ok {
			continue
		}
		f, e := os.Open(dir)
		if e != nil {
			continue
		}
		entries, e := f.ReadDir(-1)
		f.Close()
		if e != nil {
			continue
		}
		for _, entry := range entries {
			name := entry.Name()
			path := transcript.JoinPath(dir, name)
			info, e := os.Stat(path)
			if e != nil || !info.IsDir() || !skillevalcore.IsSafeName(name) {
				continue
			}
			md := transcript.JoinPath(path, "SKILL.md")
			if _, e = os.Stat(md); e != nil {
				continue
			}
			description := ""
			if body, e := os.ReadFile(md); e == nil && utf8.Valid(body) {
				description = parseFrontmatterDescription(string(body))
			}
			p := provider
			out = append(out, skillmodel.SkillSourceInfo{Kind: "provider", Name: name, Description: description, Provider: &p})
		}
	}
	return out
}
func (r *Runtime) Sources(parent context.Context, user identity.User, workspace string) (skillmodel.SkillSourcesResp, error) {
	ctx, done, e := r.admit(parent)
	if e != nil {
		return skillmodel.SkillSourcesResp{}, e
	}
	defer done()
	if e = r.o.Roles.Check(ctx, user, workspace, auth.Viewer); e != nil {
		return skillmodel.SkillSourcesResp{}, e
	}
	out := skillmodel.SkillSourcesResp{Sources: []skillmodel.SkillSourceInfo{}}
	for _, s := range r.o.Library.ListSkills() {
		out.Sources = append(out.Sources, skillmodel.SkillSourceInfo{Kind: "library", Name: s.Name, Description: s.Description})
	}
	home, codex := "", ""
	if r.o.ProviderHome != nil {
		home = *r.o.ProviderHome
	}
	if r.o.Roots.CodexHome != nil {
		codex = *r.o.Roots.CodexHome
	}
	out.Sources = append(out.Sources, providerSkillSources(home, codex)...)
	return out, nil
}
