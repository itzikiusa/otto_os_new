package switcher

import (
	"cmp"
	"container/heap"
	"slices"
	"strings"
	"unicode/utf8"
)

const hitLimit = 50

const (
	maxSnapshotCandidates  = 100_000
	maxSnapshotSearchForms = 400_000
)

type Candidate struct {
	Path    string   `json:"path"`
	Title   string   `json:"title"`
	Search  []string `json:"search"`
	Aliases []string `json:"aliases"`
	MtimeNS int64    `json:"mtime_ns"`
}

type Hit struct {
	Path  string  `json:"path"`
	Title string  `json:"title"`
	Alias *string `json:"alias"`
	Score float32 `json:"score"`
}

type searchForm struct {
	text   string
	mask   uint64
	length int
	ASCII  bool
}

// Ranker belongs to one immutable host index snapshot.
type Ranker struct {
	candidates []Candidate
	forms      []searchForm
	offsets    []int
	query      string
	matches    []int
	lastHits   []Hit
	recents    []Hit
}

// FitsSnapshot bounds the prepared index beyond the worker's encoded frame cap.
func FitsSnapshot(candidates []Candidate) bool {
	if len(candidates) > maxSnapshotCandidates {
		return false
	}
	forms := 0
	for _, candidate := range candidates {
		forms += len(candidate.Search)
		if forms > maxSnapshotSearchForms {
			return false
		}
	}
	return true
}

func Prepare(candidates []Candidate) *Ranker {
	count := 0
	for _, candidate := range candidates {
		count += len(candidate.Search)
	}
	r := &Ranker{
		candidates: candidates,
		forms:      make([]searchForm, 0, count),
		offsets:    make([]int, len(candidates)+1),
	}
	for i, candidate := range candidates {
		for _, text := range candidate.Search {
			form := searchForm{text: text, ASCII: true}
			for _, character := range text {
				form.length++
				form.ASCII = form.ASCII && character < utf8.RuneSelf
				form.mask |= charBit(character)
			}
			r.forms = append(r.forms, form)
		}
		r.offsets[i+1] = len(r.forms)
	}
	return r
}

// Rank takes the query already lowered by the index owner.
func (r *Ranker) Rank(query string) []Hit {
	if query == "" {
		if r.recents == nil {
			items := make(rankHeap, 0, hitLimit)
			for i := range r.candidates {
				c := &r.candidates[i]
				items.add(rankItem{candidate: c, match: -1, recency: c.MtimeNS})
			}
			r.recents = items.hits()
		}
		return r.recents
	}
	if query == r.query {
		return r.lastHits
	}
	args := makeQuery(query)
	items := make(rankHeap, 0, hitLimit)
	previous := r.matches
	r.matches = r.matches[:0]
	if r.query != "" && strings.HasPrefix(query, r.query) {
		// An appended subsequence can only match the previous candidates.
		// Filtering in place preserves their original order.
		for _, index := range previous {
			r.addMatch(index, args, &items)
		}
	} else {
		for index := range r.candidates {
			r.addMatch(index, args, &items)
		}
	}
	r.query = query
	r.lastHits = items.hits()
	return r.lastHits
}

func Rank(candidates []Candidate, query string) []Hit {
	return Prepare(candidates).Rank(query)
}

func (r *Ranker) addMatch(index int, query preparedQuery, items *rankHeap) {
	item := rankItem{candidate: &r.candidates[index], match: -1}
	for i, form := range r.forms[r.offsets[index]:r.offsets[index+1]] {
		if len(query.runes) > form.length || query.mask & ^form.mask != 0 {
			continue
		}
		score, matched := query.score(form)
		if matched && (item.match < 0 || score > item.score) {
			item.score = score
			item.match = i
		}
	}
	if item.match >= 0 {
		r.matches = append(r.matches, index)
		items.add(item)
	}
}

func (items *rankHeap) add(item rankItem) {
	if len(*items) < hitLimit {
		heap.Push(items, item)
	} else if compare(item, (*items)[0]) < 0 {
		(*items)[0] = item
		heap.Fix(items, 0)
	}
}

func (items rankHeap) hits() []Hit {
	slices.SortFunc(items, compare)
	hits := make([]Hit, 0, len(items))
	for _, item := range items {
		candidate := item.candidate
		hit := Hit{Path: candidate.Path, Title: candidate.Title, Score: item.score}
		if alias := item.match - 2; alias >= 0 && alias < len(candidate.Aliases) {
			hit.Alias = &candidate.Aliases[alias]
		}
		hits = append(hits, hit)
	}
	return hits
}

type preparedQuery struct {
	text  string
	runes []rune
	mask  uint64
	ASCII bool
}

func makeQuery(text string) preparedQuery {
	q := preparedQuery{text: text, runes: []rune(text), ASCII: true}
	for _, character := range q.runes {
		q.mask |= charBit(character)
		q.ASCII = q.ASCII && character < utf8.RuneSelf
	}
	return q
}

func (q preparedQuery) score(form searchForm) (float32, bool) {
	if q.ASCII && form.ASCII {
		return scoreASCII(q.text, form.text)
	}
	return fuzzyScore(q.runes, form.text)
}

func charBit(character rune) uint64 {
	return uint64(1) << (uint(lowerASCII(character)) & 63)
}

func scoreASCII(query, candidate string) (float32, bool) {
	last := -2
	queryIndex := 0
	var score float32
	for position := range len(candidate) {
		if lowerASCII(rune(candidate[position])) != lowerASCII(rune(query[queryIndex])) {
			continue
		}
		value := float32(1)
		if position == 0 || strings.IndexByte(" /-_.", candidate[position-1]) >= 0 {
			value += 1.5
		}
		if last == position-1 {
			value++
		}
		score += value
		last = position
		queryIndex++
		if queryIndex == len(query) {
			penalty := float32(float32(len(candidate)) * 0.01)
			return score - penalty, true
		}
	}
	return 0, false
}

type rankItem struct {
	candidate *Candidate
	recency   int64
	score     float32
	match     int
}

func compare(a, b rankItem) int {
	if order := cmp.Compare(b.recency, a.recency); order != 0 {
		return order
	}
	if order := cmp.Compare(b.score, a.score); order != 0 {
		return order
	}
	return cmp.Compare(a.candidate.Path, b.candidate.Path)
}

type rankHeap []rankItem

func (h rankHeap) Len() int           { return len(h) }
func (h rankHeap) Less(i, j int) bool { return compare(h[i], h[j]) > 0 }
func (h rankHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *rankHeap) Push(item any)     { *h = append(*h, item.(rankItem)) }
func (h *rankHeap) Pop() any {
	last := len(*h) - 1
	item := (*h)[last]
	(*h)[last] = rankItem{}
	*h = (*h)[:last]
	return item
}

func fuzzyScore(query []rune, candidate string) (float32, bool) {
	if len(query) == 0 {
		return 0, true
	}
	position := 0
	last := -2
	queryIndex := 0
	var previous rune
	var score float32
	for _, character := range candidate {
		if lowerASCII(character) == lowerASCII(query[queryIndex]) {
			value := float32(1)
			if position == 0 || previous == ' ' || previous == '/' || previous == '-' || previous == '_' || previous == '.' {
				value += 1.5
			}
			if last == position-1 {
				value++
			}
			score += value
			last = position
			queryIndex++
			if queryIndex == len(query) {
				penalty := float32(float32(utf8.RuneCountInString(candidate)) * 0.01)
				return score - penalty, true
			}
		}
		previous = character
		position++
	}
	return 0, false
}

func lowerASCII(character rune) rune {
	if character >= 'A' && character <= 'Z' {
		return character + ('a' - 'A')
	}
	return character
}
