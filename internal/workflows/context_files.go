package workflows

import (
	"encoding/json"
	"os"
	"otto/internal/orderedjson"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// RunContextFiles serializes registry updates. File IO is best-effort as in the
// source; callers offload blocking work at the future service boundary.
type RunContextFiles struct {
	mu          sync.Mutex
	dir         *string
	runID       string
	repos       []RepoEntry
	contentStep *string
}

func CreateRunContext(dataDir, runID string) *RunContextFiles {
	f := DisabledRunContext(runID)
	dir := filepath.Join(dataDir, "workflow-context", runID)
	if os.MkdirAll(dir, 0700) == nil {
		f.dir = &dir
	}
	return f
}
func DisabledRunContext(runID string) *RunContextFiles {
	return &RunContextFiles{runID: runID, repos: []RepoEntry{}}
}
func (f *RunContextFiles) Dir() *string {
	if f.dir == nil {
		return nil
	}
	s := *f.dir
	return &s
}
func (f *RunContextFiles) WriteNamed(name, content string) bool {
	if f.dir == nil {
		return false
	}
	return os.WriteFile(filepath.Join(*f.dir, name), []byte(content), 0600) == nil
}
func (f *RunContextFiles) WriteBrief(s string)          { f.WriteNamed(RunBriefFile, s) }
func (f *RunContextFiles) WriteInstructionsMD(s string) { f.WriteNamed(InstructionsFile, s) }
func (f *RunContextFiles) WritePromptMD(s string)       { f.WriteNamed(PromptFile, s) }
func (f *RunContextFiles) HasFile(s string) bool {
	if f.dir == nil {
		return false
	}
	_, e := os.Stat(filepath.Join(*f.dir, s))
	return e == nil
}
func (f *RunContextFiles) ReadNamed(s string) *string {
	if f.dir == nil {
		return nil
	}
	b, e := os.ReadFile(filepath.Join(*f.dir, s))
	if e != nil || !utf8.Valid(b) {
		return nil
	}
	v := string(b)
	return &v
}
func (f *RunContextFiles) writeRepos() {
	raw, _ := orderedjson.Marshal(f.repos)
	f.WriteNamed("repos.json", prettyValue(raw))
}
func (f *RunContextFiles) SetRepos(entries []RepoEntry) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.repos = cloneRepos(entries)
	f.writeRepos()
}
func cloneRepos(in []RepoEntry) []RepoEntry {
	b, _ := json.Marshal(in)
	out := []RepoEntry{}
	_ = json.Unmarshal(b, &out)
	return out
}
func (f *RunContextFiles) reloadRepos() {
	if raw := f.ReadNamed("repos.json"); raw != nil {
		var entries []RepoEntry
		if json.Unmarshal([]byte(*raw), &entries) == nil && len(entries) > 0 { // Stored RepoEntry requires source's three string fields.
			valid := true
			var maps []map[string]json.RawMessage
			_ = json.Unmarshal([]byte(*raw), &maps)
			for _, m := range maps {
				for _, k := range []string{"repo", "type", "name"} {
					if _, ok := stringSpec(m, k); !ok {
						valid = false
					}
				}
			}
			if valid {
				f.repos = entries
			}
		}
	}
}
func (f *RunContextFiles) Repos() []RepoEntry {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reloadRepos()
	return cloneRepos(f.repos)
}
func (f *RunContextFiles) MergePublished(repoID string, base, worktree *string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reloadRepos()
	clean := func(s *string) *string {
		if s == nil {
			return nil
		}
		v := strings.TrimSpace(*s)
		if v == "" {
			return nil
		}
		return &v
	}
	for i := range f.repos {
		e := &f.repos[i]
		if e.RepoID != nil && *e.RepoID == repoID {
			if w := clean(worktree); w != nil {
				e.Worktree = w
			}
			if e.Source == nil {
				if b := clean(base); b != nil {
					e.Base = b
				}
			}
			f.writeRepos()
			return
		}
	}
	name := ""
	if worktree != nil {
		name = *worktree
	}
	keep := func(v *string) *string {
		if v == nil || *v == "" {
			return nil
		}
		s := *v
		return &s
	}
	id := repoID
	f.repos = append(f.repos, RepoEntry{Repo: repoID, RepoID: &id, Kind: "worktree", Name: name, Worktree: keep(worktree), Base: keep(base)})
	f.writeRepos()
}
func (f *RunContextFiles) StepMDPath(base string) *string {
	if f.dir == nil {
		return nil
	}
	p := filepath.Join(*f.dir, base+".md")
	return &p
}
func (f *RunContextFiles) StepMDMtime(base string) *time.Time {
	p := f.StepMDPath(base)
	if p == nil {
		return nil
	}
	s, e := os.Stat(*p)
	if e != nil {
		return nil
	}
	v := s.ModTime()
	return &v
}
func (f *RunContextFiles) AdoptStep(base, kind string) {
	if IsUtilityKind(kind) {
		return
	}
	p := f.StepMDPath(base)
	if p == nil {
		return
	}
	s, e := os.Stat(*p)
	if e == nil && s.Mode().IsRegular() {
		f.mu.Lock()
		f.contentStep = &base
		f.mu.Unlock()
	}
}
func (f *RunContextFiles) names(prefix string) []string {
	out := []string{}
	if f.dir == nil {
		return out
	}
	entries, e := os.ReadDir(*f.dir)
	if e != nil {
		return out
	}
	for _, e := range entries {
		n := e.Name()
		if utf8.ValidString(n) && strings.HasPrefix(n, prefix) && strings.HasSuffix(n, ".md") {
			out = append(out, n)
		}
	}
	return out
}
func (f *RunContextFiles) ReadJiraMD() *string {
	names := f.names("jira-")
	sort.Strings(names)
	if len(names) == 0 {
		return nil
	}
	return f.ReadNamed(names[0])
}
func (f *RunContextFiles) ListStepMDs() []string {
	out := f.names("step")
	number := func(n string) uint64 {
		part, _, _ := strings.Cut(strings.TrimPrefix(n, "step"), "-")
		v, e := strconv.ParseUint(part, 10, 64)
		if e != nil {
			return ^uint64(0)
		}
		return v
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := number(out[i]), number(out[j])
		if a == b {
			return out[i] < out[j]
		}
		return a < b
	})
	return out
}
func (f *RunContextFiles) PersistStep(base, kind, name string, out json.RawMessage, logs []string, err *string, started *time.Time) []string {
	lines := []string{}
	if f.dir == nil {
		return lines
	}
	raw := prettyValue(out)
	if len(raw) > OutputJSONCap {
		end := OutputJSONCap
		for end > 0 && !utf8.RuneStart(raw[end]) {
			end--
		}
		raw = raw[:end] + "\n… [truncated by otto: output exceeded 5 MiB]"
	}
	if f.WriteNamed(base+".output.json", raw) {
		lines = append(lines, "context: wrote "+base+".output.json")
	}
	var md string
	var curatedCheck bool
	if kind == "check" && err == nil {
		md, curatedCheck = renderExprCheckStepMD(out)
	}
	wroteMD := false
	if curatedCheck {
		wroteMD = f.writeExprCheckMD(base, md)
	} else {
		mtime := f.StepMDMtime(base)
		if started != nil && mtime != nil && !mtime.Before(*started) {
			lines = append(lines, "context: kept agent-written "+base+".md")
		} else {
			wroteMD = f.WriteNamed(base+".md", RenderStepMD(kind, name, out, logs, err))
		}
	}
	if wroteMD {
		lines = append(lines, "context: wrote "+base+".md")
	}
	if err == nil && !IsUtilityKind(kind) {
		f.mu.Lock()
		f.contentStep = &base
		f.mu.Unlock()
	}
	return lines
}
// Publish the deterministic handoff atomically in the owned run directory.
// Generic and agent-written steps retain their existing persistence rules.
func (f *RunContextFiles) writeExprCheckMD(base, content string) bool {
	tmp, err := os.CreateTemp(*f.dir, ".check-handoff-")
	if err != nil {
		return false
	}
	_, writeErr := tmp.WriteString(content)
	closeErr := tmp.Close()
	if writeErr == nil && closeErr == nil && os.Rename(tmp.Name(), filepath.Join(*f.dir, base+".md")) == nil {
		return true
	}
	_ = os.Remove(tmp.Name())
	return false
}

func (f *RunContextFiles) WriteFinalOutput() []byte {
	if f.dir == nil {
		return nil
	}
	f.mu.Lock()
	var base string
	if f.contentStep != nil {
		base = *f.contentStep
	}
	f.mu.Unlock()
	if base == "" {
		return nil
	}
	b, e := os.ReadFile(filepath.Join(*f.dir, base+".md"))
	if e != nil {
		return nil
	}
	_ = os.WriteFile(filepath.Join(*f.dir, FinalOutputFile), b, 0600)
	return b
}
func (f *RunContextFiles) PreambleFor(n int, name string, iter *uint64, inner *int) string {
	if f.dir == nil {
		return ""
	}
	return AgentPreamble(*f.dir, f.HasFile(InstructionsFile), f.HasFile(PromptFile), len(f.Repos()) > 0, f.ListStepMDs(), StepBaseName(n, name, iter, inner)+".md")
}
