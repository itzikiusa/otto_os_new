package mcphttp

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/text/cases"
	"golang.org/x/text/language"
	"otto/internal/auth"
	"otto/internal/automation"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/redact"
	"otto/internal/rustutf8"
	"otto/internal/workspaces"
)

type codeMatch struct {
	File string `json:"file"`
	Line int    `json:"line"`
	Text string `json:"text"`
}
type searchLimits struct {
	max      int
	maxWalk  int
	maxBytes uint64
	deadline time.Time
}
type searchOutcome struct {
	matches []codeMatch
	stopped *string
}

func capabilityError(kind core.Kind, detail string) error {
	return core.Error{Kind: kind, Detail: detail}
}
func confineSearch(rootPath string, rel *string) (string, string, error) {
	root, e := filepath.EvalSymlinks(rootPath)
	if e != nil {
		return "", "", capabilityError(core.Invalid, "workspace root unavailable: "+capabilityOSMessage(e))
	}
	root, e = filepath.Abs(root)
	if e != nil {
		return "", "", e
	}
	if rel == nil || strings.TrimSpace(*rel) == "" {
		return root, root, nil
	}
	if filepath.IsAbs(*rel) || strings.Contains(*rel, "..") {
		return "", "", capabilityError(core.Invalid, "path must be relative and within the workspace (no '..' / absolute)")
	}
	search, e := filepath.EvalSymlinks(filepath.Join(root, *rel))
	if e != nil {
		return "", "", capabilityError(core.NotFound, "path not found")
	}
	suffix, e := filepath.Rel(root, search)
	if e != nil || suffix == ".." || strings.HasPrefix(suffix, ".."+string(filepath.Separator)) {
		return "", "", capabilityError(core.Forbidden, "path escapes the workspace root")
	}
	return root, search, nil
}
func sourceLines(s string) []string {
	if s == "" {
		return nil
	}
	parts := strings.Split(s, "\n")
	n := len(parts)
	for i := 0; i < n-1; i++ {
		parts[i] = strings.TrimSuffix(parts[i], "\r")
	}
	if parts[n-1] == "" {
		parts = parts[:n-1]
	}
	return parts
}
func prefixChars(s string, max int) string {
	r := []rune(s)
	if len(r) > max {
		return string(r[:max])
	}
	return s
}

type capabilityDirectory interface {
	ReadDir(int) ([]os.DirEntry, error)
	Close() error
}

func searchTree(ctx context.Context, root, start, needle string, limits searchLimits) searchOutcome {
	return searchTreeWithOpen(ctx, root, start, needle, limits, func(path string) (capabilityDirectory, error) { return os.Open(path) })
}
func searchTreeWithOpen(ctx context.Context, root, start, needle string, limits searchLimits, open func(string) (capabilityDirectory, error)) searchOutcome {
	out := searchOutcome{matches: []codeMatch{}}
	walked := 0
	var bytes uint64
	stack := []string{start}
	stop := func() bool {
		why := ""
		switch {
		case ctx.Err() != nil:
			why = "cancelled"
		case walked >= limits.maxWalk:
			why = "walk_limit"
		case bytes >= limits.maxBytes:
			why = "byte_budget"
		case !time.Now().Before(limits.deadline):
			why = "time_budget"
		}
		if why != "" {
			out.stopped = &why
			return true
		}
		return false
	}
	skip := map[string]bool{".git": true, "node_modules": true, "target": true, "dist": true, "build": true, ".svn": true, ".hg": true, "vendor": true, ".venv": true, "__pycache__": true}
	for len(stack) > 0 {
		dir := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if len(out.matches) >= limits.max {
			break
		}
		if stop() {
			return out
		}
		f, e := open(dir)
		if e != nil {
			continue
		}
		for {
			if len(out.matches) >= limits.max {
				break
			}
			// Source ReadDir is an iterator: do not allocate the whole directory
			// before cancellation and entry/time budgets can be observed.
			entries, readErr := f.ReadDir(1)
			if len(entries) == 0 {
				if readErr != nil {
					break
				}
				continue
			}
			for _, entry := range entries {
				walked++
				if len(out.matches) >= limits.max {
					break
				}
				if stop() {
					f.Close()
					return out
				}
				p := filepath.Join(dir, entry.Name())
				if entry.IsDir() {
					if !skip[entry.Name()] && !strings.HasPrefix(entry.Name(), ".") {
						stack = append(stack, p)
					}
					continue
				}
				if !entry.Type().IsRegular() {
					continue
				}
				meta, e := entry.Info()
				if e != nil || meta.Size() > 256*1024 {
					continue
				}
				raw, e := os.ReadFile(p)
				if e != nil {
					continue
				}
				bytes += uint64(len(raw))
				chunk := raw
				if len(chunk) > 1024 {
					chunk = chunk[:1024]
				}
				if strings.ContainsRune(string(chunk), 0) {
					continue
				}
				text := rustutf8.Lossy(raw)
				lower := cases.Lower(language.Und).String(text)
				if !strings.Contains(lower, needle) {
					continue
				}
				rel, e := filepath.Rel(root, p)
				if e != nil {
					rel = p
				}
				rel = rustutf8.Lossy([]byte(rel))
				original, folded := sourceLines(text), sourceLines(lower)
				for i, line := range original {
					if strings.Contains(folded[i], needle) {
						out.matches = append(out.matches, codeMatch{rel, i + 1, redact.RedactText(prefixChars(strings.TrimSpace(line), 240)).Value})
						if len(out.matches) >= limits.max {
							break
						}
					}
				}
			}
			if readErr != nil {
				break
			}
		}
		f.Close()
	}
	return out
}
func (h *Handler) searchCapability(ctx context.Context, a auth.Context, wid, q string, path *string, max int) (map[string]any, error) {
	if e := h.roles.Check(ctx, a.EffectiveUser, wid, auth.Viewer); e != nil {
		return nil, e
	}
	needle := strings.TrimSpace(q)
	if needle == "" {
		return nil, capabilityError(core.Invalid, "q must not be empty")
	}
	ws, e := workspaces.New(h.options.Store).Get(ctx, wid)
	if e != nil {
		return nil, e
	}
	if max > 500 {
		max = 500
	}
	root, start, e := confineSearch(ws.RootPath, path)
	if e != nil {
		return nil, e
	}
	o := searchTree(ctx, root, start, cases.Lower(language.Und).String(needle), searchLimits{max: max, maxWalk: 20000, maxBytes: 64 << 20, deadline: time.Now().Add(10 * time.Second)})
	return map[string]any{"query": needle, "root": ws.RootPath, "matches": o.matches, "truncated": len(o.matches) >= max || o.stopped != nil, "stopped": o.stopped}, nil
}
func (h *Handler) codeSearch(c *call) (any, error) {
	q, e := query(c, "q", "path", "max")
	if e != nil {
		return nil, e
	}
	needle := q.optional("q")
	if needle == nil {
		return nil, queryFailure(c, "missing field `q`")
	}
	max := 100
	if value := q.optional("max"); value != nil {
		// Rust usize::from_str accepts a single leading plus sign.
		integer := *value
		if len(integer) > 1 && integer[0] == '+' {
			integer = integer[1:]
		}
		v, e := strconv.ParseUint(integer, 10, 64)
		if e != nil {
			detail := "invalid digit found in string"
			if *value == "" {
				detail = "cannot parse integer from empty string"
			} else if errors.Is(e, strconv.ErrRange) {
				detail = "number too large to fit in target type"
			}
			return nil, queryFailure(c, "max: "+detail)
		}
		if v > 500 {
			v = 500
		}
		max = int(v)
	}
	return h.searchCapability(c.r.Context(), c.a, c.params["wid"], *needle, q.optional("path"), max)
}

type contextPacketRequest struct {
	Query       *string `json:"query"`
	StoryID     *string `json:"story_id"`
	MaxExcerpts *uint64 `json:"max_excerpts"`
}

var contextPacketSchema = httpjson.Schema{Name: "ContextPacketReq", Fields: []httpjson.Field{{Name: "query", Kind: httpjson.String, Nullable: true, Default: true}, {Name: "story_id", Kind: httpjson.String, Nullable: true, Default: true}, {Name: "max_excerpts", Kind: httpjson.Usize, Nullable: true, Default: true}}}

func (h *Handler) contextPacket(c *call) (any, error) {
	var req contextPacketRequest
	if e := decode(c, contextPacketSchema, &req); e != nil {
		return nil, e
	}
	wid := c.params["wid"]
	if e := c.requireWS(wid, auth.Viewer); e != nil {
		return nil, e
	}
	ws, e := workspaces.New(h.options.Store).Get(c.r.Context(), wid)
	if e != nil {
		return nil, e
	}
	excerpts := []codeMatch{}
	if req.Query != nil && strings.TrimSpace(*req.Query) != "" {
		max := 20
		if req.MaxExcerpts != nil {
			v := *req.MaxExcerpts
			if v > 50 {
				v = 50
			}
			max = int(v)
		}
		inner, e := h.searchCapability(c.r.Context(), c.a, wid, *req.Query, nil, max)
		if e != nil {
			return nil, e
		}
		excerpts = inner["matches"].([]codeMatch)
	}
	return map[string]any{"workspace": map[string]any{"id": ws.ID, "name": ws.Name, "root_path": ws.RootPath}, "query": req.Query, "story_id": req.StoryID, "code_excerpts": excerpts, "assembled_by": "otto.get_context_packet"}, nil
}
func validCapabilityRef(s string) bool {
	if s == "" || strings.HasPrefix(s, "-") || strings.Contains(s, "..") {
		return false
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("-_/.", c)) {
			return false
		}
	}
	return true
}
func (h *Handler) proofPack(c *call) (any, error) {
	q, e := query(c, "repo_id", "branch", "goal_loop_id")
	if e != nil {
		return nil, e
	}
	wid := c.params["wid"]
	if e = c.requireWS(wid, auth.Viewer); e != nil {
		return nil, e
	}
	pack := map[string]any{"assembled_by": "otto.get_proof_pack"}
	if id := q.optional("repo_id"); id != nil && *id != "" {
		repo, e := h.options.CapabilityGit.GetRepo(c.r.Context(), *id)
		if e != nil {
			return nil, e
		}
		if repo.WorkspaceID != wid {
			return nil, capabilityError(core.NotFound, "repo "+*id+" is not in workspace "+wid)
		}
		branch := "HEAD"
		if v := q.optional("branch"); v != nil {
			branch = *v
		}
		if !validCapabilityRef(branch) {
			return nil, capabilityError(core.Invalid, "invalid branch/ref")
		}
		args := [][]string{{"log", "-n", "20", "--pretty=format:%h %an %ad %s", "--date=short", branch}, {"status", "--porcelain"}, {"diff", "--stat", "HEAD"}}
		values := make([]*string, 3)
		var wg sync.WaitGroup
		for i := range args {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				v, e := h.readCapabilityGit(c.r.Context(), repo.Path, args[i])
				if e == nil {
					v = redact.RedactText(prefixChars(v, 8000)).Value
					values[i] = &v
				}
			}(i)
		}
		wg.Wait()
		pack["repo"] = map[string]any{"id": repo.ID, "name": repo.Name, "branch": branch, "recent_commits": values[0], "working_tree_status": values[1], "uncommitted_diffstat": values[2]}
	}
	if id := q.optional("goal_loop_id"); id != nil && *id != "" {
		gl, e := automation.NewGoalLoopsRepo(h.options.Store).Get(c.r.Context(), *id)
		if e == nil && gl.WorkspaceID == wid {
			pack["goal_loop"] = map[string]any{"id": gl.ID, "name": gl.Name, "status": gl.Status, "acceptance_criteria": gl.Definition.AcceptanceCriteria}
		}
	}
	return pack, nil
}
func (h *Handler) readCapabilityGit(ctx context.Context, path string, args []string) (string, error) {
	if h.capabilityGit != nil {
		return h.capabilityGit(ctx, path, args)
	}
	return h.options.CapabilityGit.ReadCapabilityGit(ctx, path, args)
}

func capabilityOSMessage(err error) string {
	var errno syscall.Errno
	if errors.As(err, &errno) {
		s := errno.Error()
		if s != "" {
			s = strings.ToUpper(s[:1]) + s[1:]
		}
		return fmt.Sprintf("%s (os error %d)", s, errno)
	}
	return err.Error()
}
