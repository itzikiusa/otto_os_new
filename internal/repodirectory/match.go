// Package repodirectory resolves visible registered repositories for agent
// tools. Discovery never grants permission for a later per-repository action.
package repodirectory

import (
	"fmt"
	"golang.org/x/text/cases"
	"golang.org/x/text/language"
	"os"
	"otto/internal/core"
	"sort"
	"strings"
	"unicode/utf8"
)

const MaxListed = 25

type LookupEnv func(string) (string, bool)
type Entry struct {
	Repo          Repo
	WorkspaceName string
}
type Row struct {
	ID            string  `json:"id"`
	Name          string  `json:"name"`
	Path          string  `json:"path"`
	RemoteURL     *string `json:"remote_url"`
	Provider      *string `json:"provider"`
	WorkspaceID   string  `json:"workspace_id"`
	WorkspaceName string  `json:"workspace_name"`
	Current       bool    `json:"current"`
}

func (e Entry) Row(current *string) Row {
	return Row{e.Repo.ID, e.Repo.Name, e.Repo.Path, cloneString(e.Repo.RemoteURL), cloneString(e.Repo.Provider), e.Repo.WorkspaceID, e.WorkspaceName, current != nil && *current == e.Repo.WorkspaceID}
}
func (e Entry) describe() string {
	remote := ""
	if e.Repo.RemoteURL != nil {
		remote = "  " + NormalizeRemote(*e.Repo.RemoteURL)
	}
	return fmt.Sprintf("%s  %s  (workspace: %s)%s", e.Repo.ID, e.Repo.Name, e.WorkspaceName, remote)
}
func cloneString(p *string) *string {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}
func cloneEntry(e Entry) Entry {
	e.Repo.RemoteURL = cloneString(e.Repo.RemoteURL)
	e.Repo.Provider = cloneString(e.Repo.Provider)
	e.Repo.GitAccountID = cloneString(e.Repo.GitAccountID)
	e.Repo.Forge = cloneString(e.Repo.Forge)
	return e
}

type MatchedBy string

const (
	ByID         MatchedBy = "id"
	ByPath       MatchedBy = "path"
	ByRemote     MatchedBy = "remote"
	ByName       MatchedBy = "name"
	BySessionCWD MatchedBy = "session_cwd"
)

func (m MatchedBy) String() string { return string(m) }

type MatchResult struct {
	Entry     *Entry
	MatchedBy MatchedBy
	Ambiguous []Entry
}
type Resolved struct {
	Entry     Entry
	MatchedBy MatchedBy
}

func (r Resolved) Label() string {
	return r.Entry.Repo.Name + " (workspace: " + r.Entry.WorkspaceName + ")"
}
func SortForListing(entries []Entry, current *string) {
	lower := cases.Lower(language.Und)
	sort.SliceStable(entries, func(i, j int) bool {
		a, b := entries[i], entries[j]
		ac, bc := current != nil && a.Repo.WorkspaceID == *current, current != nil && b.Repo.WorkspaceID == *current
		if ac != bc {
			return ac
		}
		aw, bw := lower.String(a.WorkspaceName), lower.String(b.WorkspaceName)
		if aw != bw {
			return aw < bw
		}
		return lower.String(a.Repo.Name) < lower.String(b.Repo.Name)
	})
}
func asciiLower(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, c := range []byte(s) {
		if c >= 'A' && c <= 'Z' {
			c += 32
		}
		b.WriteByte(c)
	}
	return b.String()
}
func NormalizeRemote(raw string) string {
	s := asciiLower(strings.TrimSpace(raw))
	rest := s
	scheme := false
	if i := strings.Index(s, "://"); i >= 0 {
		scheme = true
		rest = s[i+3:]
	}
	if at := strings.IndexByte(rest, '@'); at >= 0 && !strings.Contains(rest[:at], "/") {
		rest = rest[at+1:]
	}
	var host, path string
	if !scheme && strings.Contains(rest, ":") && !strings.HasPrefix(rest, "/") {
		host, path, _ = strings.Cut(rest, ":")
	} else {
		host, path, _ = strings.Cut(rest, "/")
	}
	host, _, _ = strings.Cut(host, ":")
	path = strings.Trim(path, "/")
	path = strings.TrimSuffix(path, ".git")
	path = strings.TrimRight(path, "/")
	if path == "" {
		return host
	}
	return host + "/" + path
}
func isPathRef(s string) bool { return strings.HasPrefix(s, "/") || strings.HasPrefix(s, "~") }
func isRemoteRef(s string) bool {
	return !isPathRef(s) && (strings.Contains(s, "://") || strings.ContainsAny(s, "/@"))
}

// NormalizePath mirrors expand_tilde and lexical trailing-slash removal. It
// deliberately does not canonicalize, inspect existence, clean '..', or fence
// repositories to the caller's current workspace/home.
func NormalizePath(p string, lookup LookupEnv) (string, bool) {
	if strings.HasPrefix(p, "~") && p != "~" && !strings.HasPrefix(p, "~/") {
		return "", false
	}
	expanded := p
	if p == "~" || strings.HasPrefix(p, "~/") {
		if lookup == nil {
			lookup = os.LookupEnv
		}
		home, found := lookup("HOME")
		if !found || !utf8.ValidString(home) {
			home, found = lookup("USERPROFILE")
			found = found && utf8.ValidString(home)
		}
		if p == "~" && found {
			expanded = home
		} else if rest, ok := strings.CutPrefix(p, "~/"); ok && found {
			expanded = strings.TrimRight(home, "/") + "/" + rest
		}
	}
	expanded = strings.TrimRight(expanded, "/")
	if expanded == "" {
		expanded = "/"
	}
	return expanded, true
}
func pathMatches(entries []Entry, path string, lookup LookupEnv) []Entry {
	want, ok := NormalizePath(path, lookup)
	if !ok {
		return nil
	}
	hits := []Entry{}
	deepest := 0
	for _, e := range entries {
		root, ok := NormalizePath(e.Repo.Path, lookup)
		if !ok || want != root && !strings.HasPrefix(want, root+"/") {
			continue
		}
		depth := len(e.Repo.Path)
		if depth > deepest {
			hits = hits[:0]
			deepest = depth
		}
		if depth == deepest {
			hits = append(hits, e)
		}
	}
	return hits
}
func remoteMatches(entries []Entry, ref string) []Entry {
	want := NormalizeRemote(ref)
	if want == "" {
		return nil
	}
	hits := []Entry{}
	for _, e := range entries {
		if e.Repo.RemoteURL != nil {
			have := NormalizeRemote(*e.Repo.RemoteURL)
			if have == want || strings.HasSuffix(have, "/"+want) {
				hits = append(hits, e)
			}
		}
	}
	return hits
}
func settle(hits []Entry, by MatchedBy, prefer *string) MatchResult {
	if len(hits) == 0 {
		return MatchResult{}
	}
	if len(hits) == 1 {
		e := cloneEntry(hits[0])
		return MatchResult{Entry: &e, MatchedBy: by}
	}
	preferred := []Entry{}
	for _, e := range hits {
		if prefer != nil && e.Repo.WorkspaceID == *prefer {
			preferred = append(preferred, e)
		}
	}
	if len(preferred) == 1 {
		e := cloneEntry(preferred[0])
		return MatchResult{Entry: &e, MatchedBy: by}
	}
	out := make([]Entry, len(hits))
	for i, e := range hits {
		out[i] = cloneEntry(e)
	}
	return MatchResult{Ambiguous: out}
}
func Match(entries []Entry, reference string, preferWorkspace *string, lookup LookupEnv) MatchResult {
	reference = strings.TrimSpace(reference)
	if reference == "" {
		return MatchResult{}
	}
	for _, e := range entries {
		if e.Repo.ID == reference {
			return settle([]Entry{e}, ByID, preferWorkspace)
		}
	}
	if isPathRef(reference) {
		return settle(pathMatches(entries, reference, lookup), ByPath, preferWorkspace)
	}
	remoteLike := isRemoteRef(reference)
	if remoteLike {
		hits := remoteMatches(entries, reference)
		if len(hits) > 0 {
			return settle(hits, ByRemote, preferWorkspace)
		}
	}
	name := strings.TrimRight(reference, "/")
	if i := strings.LastIndexAny(name, "/:"); i >= 0 {
		name = name[i+1:]
	}
	name = strings.TrimSuffix(name, ".git")
	hits := []Entry{}
	for _, e := range entries {
		if (!remoteLike || e.Repo.RemoteURL == nil) && asciiLower(e.Repo.Name) == asciiLower(name) {
			hits = append(hits, e)
		}
	}
	return settle(hits, ByName, preferWorkspace)
}
func AmbiguousError(reference string, hits []Entry) error {
	list := make([]string, 0, min(MaxListed, len(hits)))
	for _, e := range hits[:min(MaxListed, len(hits))] {
		list = append(list, "- "+e.describe())
	}
	return core.Error{Kind: core.Conflict, Detail: fmt.Sprintf("repo reference '%s' matches %d repos — pass one of these ids as repo_id:\n%s", reference, len(hits), strings.Join(list, "\n"))}
}
func NotFoundError(what, reference string, entries []Entry) error {
	if len(entries) == 0 {
		return core.Error{Kind: core.NotFound, Detail: what + ": you have no registered git repositories in any workspace you can read. Register it in Otto (Git → Add repository) first."}
	}
	needle := strings.TrimRight(reference, "/")
	if i := strings.LastIndexAny(needle, "/:"); i >= 0 {
		needle = needle[i+1:]
	}
	for strings.HasSuffix(needle, ".git") {
		needle = strings.TrimSuffix(needle, ".git")
	}
	lower := cases.Lower(language.Und)
	needle = lower.String(needle)
	near := []Entry{}
	if len(needle) >= 3 {
		for _, e := range entries {
			name := lower.String(e.Repo.Name)
			if strings.Contains(name, needle) || strings.Contains(needle, name) {
				near = append(near, e)
			}
		}
	}
	heading, pool := "Repositories you can use", entries
	if len(near) > 0 {
		heading, pool = "Closest matches", near
	}
	lines := make([]string, 0, min(MaxListed, len(pool)))
	for _, e := range pool[:min(MaxListed, len(pool))] {
		lines = append(lines, "- "+e.describe())
	}
	list := strings.Join(lines, "\n")
	if more := len(pool) - MaxListed; more > 0 {
		list += fmt.Sprintf("\n… and %d more — call otto_list_repos for the full list", more)
	}
	return core.Error{Kind: core.NotFound, Detail: fmt.Sprintf("%s (searched %d repos across every workspace you can read). %s:\n%s\nPass an id above as repo_id, or a repo name, local path, or remote (owner/repo). If the repo is not registered in Otto, add it under Git → Add repository.", what, len(entries), heading, list)}
}
