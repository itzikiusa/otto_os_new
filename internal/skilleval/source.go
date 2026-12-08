package skilleval

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"otto/internal/contextengine"
	"otto/internal/core"
	"otto/internal/sessions/names"
	"otto/internal/skillevalcore"
	"otto/internal/skillmodel"
	"otto/internal/transcript"
	"strings"
	"syscall"
	"unicode/utf8"
)

type ResolvedSkill struct{ Name, Body string }

// SourceResolver captures source path roots once; it does not discover a live
// user profile while handling a request. Path sources retain source authority.
type SourceResolver struct {
	Library       *contextengine.Library
	Home, TempDir string
}

func (s SourceResolver) Resolve(ctx context.Context, q skillmodel.SkillSourceReq) (ResolvedSkill, error) {
	if e := ctx.Err(); e != nil {
		return ResolvedSkill{}, e
	}
	switch q.Kind {
	case "library":
		if v := s.Library.GetSkill(q.Reference); v != nil {
			return ResolvedSkill{Name: v.Name, Body: v.Body}, nil
		}
		return ResolvedSkill{}, core.Error{Kind: core.NotFound, Detail: fmt.Sprintf("library skill '%s'", q.Reference)}
	case "provider":
		provider := "claude"
		if q.Provider != nil {
			provider = *q.Provider
		}
		if !skillevalcore.IsSafeName(q.Reference) {
			return ResolvedSkill{}, core.Error{Kind: core.Invalid, Detail: "unsafe skill name"}
		}
		if s.Home == "" {
			return ResolvedSkill{}, core.Error{Kind: core.Internal, Detail: "no home dir"}
		}
		p := transcript.JoinPath(s.Home, "."+provider, "skills", q.Reference, "SKILL.md")
		body, e := readSkillText(p)
		if e != nil {
			return ResolvedSkill{}, core.Error{Kind: core.NotFound, Detail: fmt.Sprintf("%s skill '%s': %s", provider, q.Reference, sourceIOError(e))}
		}
		return ResolvedSkill{Name: q.Reference, Body: body}, nil
	case "path":
		info, e := os.Stat(q.Reference)
		if e != nil {
			return ResolvedSkill{}, core.Error{Kind: core.NotFound, Detail: fmt.Sprintf("path '%s'", q.Reference)}
		}
		p := q.Reference
		name := ""
		lower := names.Lower(p)
		archive := strings.HasSuffix(lower, ".zip") || strings.HasSuffix(lower, ".gz") || strings.HasSuffix(lower, ".tgz")
		if archive {
			dest := transcript.JoinPath(s.TempDir, "otto-skill-extract-"+skillevalcore.ShortID(core.NewID()))
			if e = s.extractArchive(ctx, p, dest); e != nil {
				return ResolvedSkill{}, e
			}
			p = findSkillFile(ctx, dest)
			if p == "" {
				return ResolvedSkill{}, core.Error{Kind: core.NotFound, Detail: "no SKILL.md / .md inside archive"}
			}
			name = strings.TrimSuffix(pathStem(q.Reference), ".tar")
		} else if info.IsDir() {
			p = findSkillFile(ctx, p)
			if p == "" {
				return ResolvedSkill{}, core.Error{Kind: core.NotFound, Detail: "no SKILL.md / .md in folder"}
			}
			name = pathName(q.Reference)
		} else {
			name = pathStem(p)
			if pathName(p) == "SKILL.md" {
				if parent := transcript.ParentPath(p); parent != nil {
					name = pathName(*parent)
				} else {
					name = ""
				}
			}
		}
		if e = ctx.Err(); e != nil {
			return ResolvedSkill{}, e
		}
		if name == "" {
			name = "skill"
		}
		body, e := readSkillText(p)
		if e != nil {
			return ResolvedSkill{}, core.Error{Kind: core.Internal, Detail: "read skill file: " + sourceIOError(e)}
		}
		return ResolvedSkill{Name: skillevalcore.SanitizeName(name), Body: body}, nil
	default:
		return ResolvedSkill{}, core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("unknown skill source kind '%s'", q.Kind)}
	}
}
func readSkillText(path string) (string, error) {
	b, e := os.ReadFile(path)
	if e != nil {
		return "", e
	}
	if !utf8.Valid(b) {
		return "", errors.New("stream did not contain valid UTF-8")
	}
	return string(b), nil
}
func pathName(p string) string {
	p = strings.TrimRight(p, "/")
	for strings.HasSuffix(p, "/.") {
		p = strings.TrimRight(strings.TrimSuffix(p, "/."), "/")
	}
	i := strings.LastIndexByte(p, '/')
	n := p[i+1:]
	if n == "." || n == ".." {
		return ""
	}
	return n
}
func pathStem(p string) string {
	n := pathName(p)
	i := strings.LastIndexByte(n, '.')
	if i > 0 {
		return n[:i]
	}
	return n
}
func findSkillFile(ctx context.Context, dir string) string {
	stack := []string{dir}
	fallback := ""
	for len(stack) > 0 && ctx.Err() == nil {
		p := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		f, e := os.Open(p)
		if e != nil {
			continue
		}
		entries, _ := f.ReadDir(-1)
		f.Close()
		for _, v := range entries {
			path := transcript.JoinPath(p, v.Name())
			info, e := os.Stat(path)
			if e != nil {
				continue
			}
			if info.IsDir() {
				stack = append(stack, path)
			} else if v.Name() == "SKILL.md" {
				return path
			} else if strings.LastIndexByte(v.Name(), '.') > 0 && strings.HasSuffix(v.Name(), ".md") && fallback == "" {
				fallback = path
			}
		}
	}
	return fallback
}
func (s SourceResolver) extractArchive(ctx context.Context, path, dest string) error {
	if e := os.MkdirAll(dest, 0777); e != nil {
		return core.Error{Kind: core.Internal, Detail: "create extract dir: " + sourceIOError(e)}
	}
	lower := names.Lower(path)
	var command string
	var args []string
	if strings.HasSuffix(lower, ".zip") {
		command = "unzip"
		args = []string{"-o", path, "-d", dest}
	} else if strings.HasSuffix(lower, ".gz") || strings.HasSuffix(lower, ".tgz") {
		command = "tar"
		args = []string{"-xzf", path, "-C", dest}
	} else {
		return core.Error{Kind: core.Invalid, Detail: "unsupported archive type: " + path}
	}
	cmd := exec.CommandContext(ctx, command, args...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if e := cmd.Run(); e != nil {
		var exit *exec.ExitError
		if errors.As(e, &exit) {
			return core.Error{Kind: core.Upstream, Detail: fmt.Sprintf("extract failed (exit exit status: %d)", exit.ExitCode())}
		}
		return core.Error{Kind: core.Internal, Detail: "spawn extractor: " + sourceIOError(e)}
	}
	return nil
}
func sourceIOError(e error) string {
	var errno syscall.Errno
	if errors.As(e, &errno) {
		s := errno.Error()
		if len(s) > 0 && s[0] >= 'a' && s[0] <= 'z' {
			s = string(s[0]-32) + s[1:]
		}
		return fmt.Sprintf("%s (os error %d)", s, errno)
	}
	return e.Error()
}
