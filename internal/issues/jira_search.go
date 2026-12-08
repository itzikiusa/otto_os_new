package issues

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"strings"
	"sync"
	"time"
)

const jqlPage uint32 = 100
const jqlWindow uint32 = 25
const summaryFields = "summary,status,issuetype,parent,assignee,fixVersions,updated"
const jqlWalkTTL = 600 * time.Second
const jqlWalksMax = 32
const jqlPagesKept = 8

type jqlCachedPage struct {
	issues []IssueSummary
	next   *string
}
type jqlWalk struct {
	tokens  map[uint32]string
	pages   map[uint32]jqlCachedPage
	touched time.Time
}

func newJQLWalk() *jqlWalk {
	return &jqlWalk{tokens: map[uint32]string{}, pages: map[uint32]jqlCachedPage{}}
}
func (w *jqlWalk) resume(start uint32) (uint32, *string) {
	var offset uint32
	var next *string
	for o, t := range w.tokens {
		if o <= start && (next == nil || o > offset) {
			offset = o
			t := t
			next = &t
		}
	}
	return offset, next
}
func cloneString(p *string) *string {
	if p == nil {
		return nil
	}
	s := *p
	return &s
}
func cloneIssueSummaries(in []IssueSummary) []IssueSummary {
	out := append([]IssueSummary{}, in...)
	for i := range out {
		out[i].ParentKey = cloneString(out[i].ParentKey)
		out[i].Assignee = cloneString(out[i].Assignee)
		out[i].Updated = cloneString(out[i].Updated)
		out[i].FixVersions = append([]string{}, out[i].FixVersions...)
	}
	return out
}
func (w *jqlWalk) cachedPage(offset uint32) ([]IssueSummary, *string, bool) {
	p, ok := w.pages[offset]
	return cloneIssueSummaries(p.issues), cloneString(p.next), ok
}
func (w *jqlWalk) record(offset uint32, issues []IssueSummary, next *string) {
	if len(issues) > 0 && next != nil {
		w.tokens[offset+uint32(len(issues))] = *next
	}
	w.pages[offset] = jqlCachedPage{cloneIssueSummaries(issues), cloneString(next)}
	for len(w.pages) > jqlPagesKept {
		first := ^uint32(0)
		for key := range w.pages {
			first = min(first, key)
		}
		delete(w.pages, first)
	}
	w.touched = time.Now()
}

var jqlWalkCache = struct {
	sync.Mutex
	walks map[[32]byte]*jqlWalk
}{walks: map[[32]byte]*jqlWalk{}}

func jqlWalkKey(base, auth, jql string) [32]byte {
	h := sha256.New()
	for _, s := range []string{strings.TrimRight(base, "/"), auth, jql} {
		var size [8]byte
		binary.LittleEndian.PutUint64(size[:], uint64(len(s)))
		h.Write(size[:])
		h.Write([]byte(s))
	}
	var sum [32]byte
	copy(sum[:], h.Sum(nil))
	return sum
}
func withJQLWalks[T any](f func(map[[32]byte]*jqlWalk) T) T {
	jqlWalkCache.Lock()
	defer jqlWalkCache.Unlock()
	now := time.Now()
	for key, w := range jqlWalkCache.walks {
		if !w.touched.IsZero() && now.Sub(w.touched) >= jqlWalkTTL {
			delete(jqlWalkCache.walks, key)
		}
	}
	for len(jqlWalkCache.walks) > jqlWalksMax {
		var oldest [32]byte
		first := true
		var t time.Time
		for key, w := range jqlWalkCache.walks {
			if first || w.touched.Before(t) {
				oldest, t, first = key, w.touched, false
			}
		}
		delete(jqlWalkCache.walks, oldest)
	}
	return f(jqlWalkCache.walks)
}
func BuildJQL(q string, project *string) string {
	if strings.TrimSpace(q) == "" {
		base := "assignee = currentUser() ORDER BY updated DESC"
		if project != nil {
			return `project = "` + escapeJQL(*project) + `" AND ` + base
		}
		return base
	}
	eq := escapeJQL(q)
	if project != nil {
		ep := escapeJQL(*project)
		inner := ""
		digits := q != ""
		for i := 0; i < len(q); i++ {
			digits = digits && q[i] >= '0' && q[i] <= '9'
		}
		if digits {
			inner = fmt.Sprintf(`(key = "%s-%s" OR summary ~ "%s*" OR text ~ "%s")`, ep, eq, eq, eq)
		} else if IsIssueKey(q) {
			inner = `key = "` + eq + `"`
		} else {
			inner = fmt.Sprintf(`(summary ~ "%s*" OR text ~ "%s")`, eq, eq)
		}
		return `project = "` + ep + `" AND ` + inner + ` ORDER BY updated DESC`
	}
	if IsIssueKey(q) {
		return `key = "` + eq + `" ORDER BY updated DESC`
	}
	return fmt.Sprintf(`text ~ "%s" OR summary ~ "%s*" ORDER BY updated DESC`, eq, eq)
}
func escapeJQL(s string) string {
	s = strings.ReplaceAll(strings.ReplaceAll(s, `\`, `\\`), `"`, `\"`)
	return strings.NewReplacer("\n", " ", "\r", " ", "\t", " ").Replace(s)
}
func IsIssueKey(s string) bool {
	if len(s) == 0 || s[0] < 'A' || s[0] > 'Z' {
		return false
	}
	dash := false
	digits := 0
	for i := 1; i < len(s); i++ {
		c := s[i]
		if !dash {
			if c == '-' {
				dash = true
			} else if !(c >= 'A' && c <= 'Z' || c >= '0' && c <= '9') {
				return false
			}
		} else {
			if c >= '0' && c <= '9' {
				digits++
			} else {
				return false
			}
		}
	}
	return dash && digits > 0
}
func newSearchUnavailable(status int) bool { return status == 404 || status == 405 }
