package handover

import (
	"context"
	"os"
	"otto/internal/handovertext"
	"otto/internal/rustutf8"
	"otto/internal/sessionmodel"
	"strings"
	"unicode/utf8"
)

// NewContextGatherer captures source OS environment presence independently of
// selected daemon profile HOME. No filesystem discovery happens at construction.
func NewContextGatherer(environment []string, scrollback func(string, int) []byte) func(context.Context, sessionmodel.Session) (string, error) {
	if environment == nil {
		environment = os.Environ()
	}
	values := map[string]string{}
	for _, entry := range environment {
		if k, v, ok := strings.Cut(entry, "="); ok {
			if _, exists := values[k]; !exists {
				values[k] = v
			}
		}
	}
	return func(ctx context.Context, source sessionmodel.Session) (string, error) {
		if e := ctx.Err(); e != nil {
			return "", e
		}
		if source.Provider == "claude" && source.ProviderSessionID != nil {
			home, ok := values["HOME"]
			if !ok || !utf8.ValidString(home) {
				home, ok = values["USERPROFILE"]
			}
			if ok && utf8.ValidString(home) {
				if path := findTranscript(ctx, home, source.CWD, *source.ProviderSessionID); path != "" {
					if content, e := os.ReadFile(path); e == nil && utf8.Valid(content) {
						digest := handovertext.TranscriptDigest(string(content), handovertext.ContextCap)
						if strings.TrimSpace(digest) != "" {
							return digest, nil
						}
					}
				}
			}
		}
		if e := ctx.Err(); e != nil {
			return "", e
		}
		if scrollback == nil {
			return "", nil
		}
		text := strings.TrimSpace(handovertext.StripANSI(rustutf8.Lossy(scrollback(source.ID, 600))))
		if text == "" {
			return "", nil
		}
		return handovertext.TailCap(text, handovertext.ContextCap), nil
	}
}

// Rust PathBuf::join retains raw parent components; filepath.Join would change
// symlink/.. traversal. Absolute child semantics are retained as in the source.
func joinRaw(parent, child string) string {
	if strings.HasPrefix(child, "/") {
		return child
	}
	if parent == "" {
		return child
	}
	if strings.HasSuffix(parent, "/") {
		return parent + child
	}
	return parent + "/" + child
}
func regular(path string) bool { s, e := os.Stat(path); return e == nil && s.Mode().IsRegular() }
func findTranscript(ctx context.Context, home, cwd, sid string) string {
	projects := joinRaw(joinRaw(home, ".claude"), "projects")
	encoded := strings.Map(func(c rune) rune {
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' {
			return c
		}
		return '-'
	}, cwd)
	name := sid + ".jsonl"
	exact := joinRaw(joinRaw(projects, encoded), name)
	if regular(exact) {
		return exact
	}
	dir, e := os.Open(projects)
	if e != nil {
		return ""
	}
	defer dir.Close()
	for {
		if ctx.Err() != nil {
			return ""
		}
		entries, e := dir.ReadDir(1)
		for _, entry := range entries {
			if entry.IsDir() {
				path := joinRaw(joinRaw(projects, entry.Name()), name)
				if regular(path) {
					return path
				}
			}
		}
		if e != nil {
			return ""
		}
	}
}
