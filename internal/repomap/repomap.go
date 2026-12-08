// Package repomap creates source-compatible tree-sitter/PageRank repository maps.
// It reads source trees; it never executes code or modifies repository files.
package repomap

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

type Options struct {
	MaxFiles     uint64
	MaxFileBytes uint64
	MaxLines     uint64
	Budget       time.Duration
}

func DefaultOptions() Options {
	return Options{MaxFiles: 400, MaxFileBytes: 256 * 1024, MaxLines: 100, Budget: 400 * time.Millisecond}
}
func pagerank(n int, edges []map[int]float64) []float64 {
	if n == 0 {
		return []float64{}
	}
	weight := make([]float64, n)
	for i, edge := range edges {
		for _, w := range edge {
			weight[i] += w
		}
	}
	rank := make([]float64, n)
	for i := range rank {
		rank[i] = 1 / float64(n)
	}
	damping := float64(.85)
	for iteration := 0; iteration < 30; iteration++ {
		next := make([]float64, n)
		for i := range next {
			next[i] = (1.0 - damping) / float64(n)
		}
		for i, edge := range edges {
			if weight[i] <= 0 {
				continue
			}
			share := damping * rank[i] / weight[i]
			for j, w := range edge {
				next[j] += share * w
			}
		}
		rank = next
	}
	return rank
}
func render(files []fileSymbols, ranks []float64, refs map[string]int, maxLines uint64) string {
	order := make([]int, 0, len(files))
	for i, f := range files {
		if len(f.defs) > 0 {
			order = append(order, i)
		}
	}
	sort.SliceStable(order, func(i, j int) bool {
		a, b := order[i], order[j]
		if ranks[a] != ranks[b] {
			return ranks[a] > ranks[b]
		}
		return files[a].rel < files[b].rel
	})
	var out strings.Builder
	lines := uint64(0)
	for _, fi := range order {
		if lines >= maxLines {
			break
		}
		f := files[fi]
		defs := append([]definition(nil), f.defs...)
		sort.SliceStable(defs, func(i, j int) bool {
			a, b := defs[i], defs[j]
			if refs[a.name] != refs[b.name] {
				return refs[a.name] > refs[b.name]
			}
			return a.line < b.line
		})
		unique := defs[:0]
		for _, d := range defs {
			if len(unique) > 0 {
				last := unique[len(unique)-1]
				if last.name == d.name && last.line == d.line {
					continue
				}
			}
			unique = append(unique, d)
		}
		fmt.Fprintf(&out, "%s:\n", f.rel)
		lines++
		for i, d := range unique {
			if i >= 8 || lines >= maxLines {
				break
			}
			fmt.Fprintf(&out, "  %d: %s\n", d.line+1, d.signature)
			lines++
		}
	}
	return strings.TrimRightFunc(out.String(), unicode.IsSpace)
}
func Build(root string, opts Options) (string, bool) {
	if root == "" {
		return "", false
	}
	start := time.Now()
	files := make([]fileSymbols, 0)
	defFiles := make(map[string]map[int]bool)
	walkSources(root, opts.MaxFileBytes, func() bool { return time.Since(start) <= opts.Budget && uint64(len(files)) < opts.MaxFiles }, func(path string) bool {
		if time.Since(start) > opts.Budget || uint64(len(files)) >= opts.MaxFiles {
			return false
		}
		extension := strings.TrimPrefix(filepath.Ext(path), ".")
		if !utf8.ValidString(extension) || languageFor(extension) == nil {
			return true
		}
		meta, e := os.Stat(path)
		if e == nil && uint64(meta.Size()) > opts.MaxFileBytes {
			return true
		}
		data, e := os.ReadFile(path)
		if e != nil || !utf8.Valid(data) {
			return true
		}
		defs, refs, ok := extract(extension, string(data))
		if !ok || len(defs) == 0 && len(refs) == 0 {
			return true
		}
		absoluteRoot, _ := filepath.Abs(root)
		rel, e := filepath.Rel(absoluteRoot, path)
		if e != nil {
			rel = path
		}
		if rel == "." {
			rel = ""
		}
		rel = lossyPath(rel)
		index := len(files)
		for _, d := range defs {
			if defFiles[d.name] == nil {
				defFiles[d.name] = make(map[int]bool)
			}
			defFiles[d.name][index] = true
		}
		files = append(files, fileSymbols{rel: rel, defs: defs, refs: refs})
		return true
	})
	hasDefs := false
	for _, f := range files {
		if len(f.defs) > 0 {
			hasDefs = true
			break
		}
	}
	if !hasDefs {
		return "", false
	}
	edges := make([]map[int]float64, len(files))
	totals := make(map[string]int)
	for i, f := range files {
		edges[i] = make(map[int]float64)
		for name, count := range f.refs {
			external := false
			for j := range defFiles[name] {
				if j != i {
					edges[i][j] += float64(count)
					external = true
				}
			}
			if external {
				totals[name] += count
			}
		}
	}
	text := render(files, pagerank(len(files), edges), totals, opts.MaxLines)
	if strings.TrimSpace(text) == "" {
		return "", false
	}
	return text, true
}
func repoSignature(root string) (string, bool) {
	head, e := os.ReadFile(filepath.Join(root, ".git", "HEAD"))
	if e != nil || !utf8.Valid(head) {
		return "", false
	}
	text := strings.TrimSpace(string(head))
	if strings.HasPrefix(text, "ref: ") {
		ref := strings.TrimPrefix(text, "ref: ")
		if oid, e := os.ReadFile(filepath.Join(root, ".git", ref)); e == nil && utf8.Valid(oid) {
			return strings.TrimSpace(string(oid)), true
		}
		return ref, true
	}
	return text, true
}

type cachedMap struct{ signature, text string }

var cache = struct {
	sync.Mutex
	values map[string]cachedMap
}{values: make(map[string]cachedMap)}

func Cached(root string, opts Options) (string, bool) {
	sig, hasSig := repoSignature(root)
	if hasSig {
		cache.Lock()
		entry, ok := cache.values[root]
		cache.Unlock()
		if ok && entry.signature == sig {
			return entry.text, true
		}
	}
	text, ok := Build(root, opts)
	if !ok {
		return "", false
	}
	if hasSig {
		cache.Lock()
		cache.values[root] = cachedMap{signature: sig, text: text}
		cache.Unlock()
	}
	return text, true
}
func ForContext(root string, maxLines uint64) (string, bool) {
	opts := DefaultOptions()
	opts.MaxLines = maxLines
	return Cached(root, opts)
}

// Path::to_string_lossy replaces each invalid UTF-8 error group, rather than
// collapsing every adjacent invalid byte as strings.ToValidUTF8 does.
func lossyPath(s string) string {
	var out strings.Builder
	for len(s) > 0 {
		r, n := utf8.DecodeRuneInString(s)
		if r != utf8.RuneError || n > 1 {
			out.WriteString(s[:n])
			s = s[n:]
			continue
		}
		length := 1
		want := 1
		b := s[0]
		switch {
		case b >= 0xc2 && b <= 0xdf:
			want = 2
		case b >= 0xe0 && b <= 0xef:
			want = 3
		case b >= 0xf0 && b <= 0xf4:
			want = 4
		}
		for length < want && length < len(s) {
			c := s[length]
			valid := c >= 0x80 && c <= 0xbf
			if length == 1 {
				valid = valid && !(b == 0xe0 && c < 0xa0) && !(b == 0xed && c > 0x9f) && !(b == 0xf0 && c < 0x90) && !(b == 0xf4 && c > 0x8f)
			}
			if !valid {
				break
			}
			length++
		}
		out.WriteRune(utf8.RuneError)
		s = s[length:]
	}
	return out.String()
}
