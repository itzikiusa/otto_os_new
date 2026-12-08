package contextengine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"otto/internal/workspacehttp"
)

type RepoMap func(string, uint64) (string, bool)
type Options struct {
	Library     *Library
	ContextRoot string
	Env         func(string) (string, bool)
	RepoMap     RepoMap
	Warn        func(string, error)
}
type Engine struct{ o Options }
type Injection struct {
	Args []string
	Env  [][2]string
}

func New(o Options) (*Engine, error) {
	if o.Library == nil || o.ContextRoot == "" || o.Env == nil {
		return nil, errors.New("contextengine: actual library, explicit context root and environment are required")
	}
	return &Engine{o}, nil
}
func EncodeCWD(cwd string) string {
	var out strings.Builder
	for _, r := range cwd {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			out.WriteRune(r)
		} else {
			out.WriteByte('-')
		}
	}
	return out.String()
}
func (e *Engine) BundleDir(provider, cwd string) string {
	return filepath.Join(e.o.ContextRoot, provider, EncodeCWD(cwd))
}
func (e *Engine) warn(path string, err error) {
	if err != nil && e.o.Warn != nil {
		e.o.Warn(path, err)
	}
}
func (e *Engine) Materialize(ctx context.Context, c workspacehttp.ContextConfig, cwd, provider string) (workspacehttp.MaterializeProviderResult, error) {
	r, _, err := e.Provision(ctx, c, cwd, provider, nil)
	return r, err
}
func (e *Engine) Provision(_ context.Context, c workspacehttp.ContextConfig, cwd, provider string, home *string) (workspacehttp.MaterializeProviderResult, Injection, error) {
	p, err := e.plan(c, cwd, provider)
	if err != nil {
		return workspacehttp.MaterializeProviderResult{}, Injection{}, err
	}
	r := e.execute(p)
	inj := Injection{}
	if !p.skipped {
		inj = e.injection(provider, p.bundle, home)
	}
	return r, inj, nil
}
func (e *Engine) Preview(_ context.Context, c workspacehttp.ContextConfig, cwd, provider string) (workspacehttp.PreviewProvider, error) {
	p, err := e.plan(c, cwd, provider)
	if err != nil {
		return workspacehttp.PreviewProvider{}, err
	}
	return describe(p), nil
}
func (e *Engine) ResumeInjection(cwd, provider string, home *string) Injection {
	dir := e.BundleDir(provider, cwd)
	if info, err := os.Stat(dir); err == nil && info.IsDir() {
		return e.injection(provider, dir, home)
	}
	return Injection{}
}
func (e *Engine) injection(provider, dir string, home *string) Injection {
	ctx := filepath.Join(dir, contextFile(provider))
	regular := func(path string) bool { info, err := os.Stat(path); return err == nil && info.Mode().IsRegular() }
	switch provider {
	case "claude":
		args := []string{"--add-dir=" + dir}
		if regular(ctx) {
			args = append(args, "--append-system-prompt-file="+ctx)
		}
		settings := filepath.Join(dir, "settings.json")
		if regular(settings) {
			args = append(args, "--settings="+settings)
		}
		return Injection{Args: args}
	case "agy":
		return Injection{Args: []string{"--add-dir=" + dir}}
	case "codex":
		if home == nil {
			e.syncCodexShadow(dir)
		}
		args := []string{"--add-dir=" + dir}
		if text, ok := readText(ctx); ok {
			if text = strings.TrimSpace(text); text != "" {
				args = append(args, "-c", "developer_instructions="+text)
			}
		}
		shadow := filepath.Join(dir, "codex-home")
		if home != nil {
			shadow = *home
		}
		return Injection{Args: args, Env: [][2]string{{"CODEX_HOME", shadow}}}
	case "grok":
		if regular(ctx) {
			return Injection{Args: []string{"--rules=" + ctx}}
		}
	}
	return Injection{}
}
func (e *Engine) syncCodexShadow(bundle string) {
	shadow := filepath.Join(bundle, "codex-home")
	if err := os.MkdirAll(shadow, 0777); err != nil {
		e.warn(shadow, err)
		return
	}
	legacy := filepath.Join(bundle, "skills")
	destSkills := filepath.Join(shadow, "skills")
	if info, err := os.Stat(legacy); err == nil && info.IsDir() {
		if _, err := os.Stat(destSkills); os.IsNotExist(err) {
			_, err = copyDir(legacy, destSkills)
			e.warn(legacy, err)
		}
	}
	source, ok := e.o.Env("CODEX_HOME")
	if !ok || source == "" {
		if home, exists := e.o.Env("HOME"); exists {
			source = filepath.Join(home, ".codex")
			ok = true
		} else {
			ok = false
		}
	}
	if !ok || source == shadow {
		return
	}
	if info, err := os.Stat(source); err != nil || !info.IsDir() {
		return
	}
	entries, err := os.ReadDir(source)
	if err != nil {
		e.warn(source, err)
		return
	}
	for _, entry := range entries {
		if entry.Name() == "skills" {
			continue
		}
		dest := filepath.Join(shadow, entry.Name())
		if _, err := os.Lstat(dest); err == nil {
			continue
		}
		e.warn(dest, os.Symlink(filepath.Join(source, entry.Name()), dest))
	}
}
func rustLines(s string) []string {
	if s == "" {
		return nil
	}
	lines := strings.Split(s, "\n")
	count := len(lines)
	if strings.HasSuffix(s, "\n") {
		lines = lines[:count-1]
	}
	for i := range lines {
		if i < count-1 {
			lines[i] = strings.TrimSuffix(lines[i], "\r")
		}
	}
	return lines
}

func lossy(raw []byte) string {
	var out strings.Builder
	for len(raw) > 0 {
		r, n := utf8.DecodeRune(raw)
		if r == utf8.RuneError && n == 1 {
			lead := raw[0]
			width := 1
			switch {
			case lead >= 0xc2 && lead <= 0xdf:
				width = 2
			case lead >= 0xe0 && lead <= 0xef:
				width = 3
			case lead >= 0xf0 && lead <= 0xf4:
				width = 4
			}
			take := 1
			for take < width && take < len(raw) {
				b := raw[take]
				valid := b >= 0x80 && b <= 0xbf
				if take == 1 {
					switch lead {
					case 0xe0:
						valid = b >= 0xa0 && b <= 0xbf
					case 0xed:
						valid = b >= 0x80 && b <= 0x9f
					case 0xf0:
						valid = b >= 0x90 && b <= 0xbf
					case 0xf4:
						valid = b >= 0x80 && b <= 0x8f
					}
				}
				if !valid {
					break
				}
				take++
			}
			out.WriteRune(utf8.RuneError)
			raw = raw[take:]
		} else {
			out.WriteRune(r)
			raw = raw[n:]
		}
	}
	return out.String()
}

var _ workspacehttp.ContextEngine = (*Engine)(nil)
