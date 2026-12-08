package threadhistory

import (
	"cmp"
	"errors"
	"slices"
	"sort"
)

const (
	maxTailTurns      = 200
	maxPageTurns      = 100
	compactTailItems  = 320
	compactLineItems  = 600
	minimumLineBudget = 100
	maximumLineBudget = 50_000
	defaultBeforeSize = 20
)

// Stored history references a fixed, authenticated snapshot captured by the host.
// Positions refer only to rows in this request. The host retains the saved values
// and materializes the selected view without passing full tool output over IPC.
type historyRequest struct {
	Turns      []historyTurn       `json:"turns"`
	Items      []historyItem       `json:"items"`
	Requests   []historyRequestRef `json:"requests"`
	Plans      []historyRequestRef `json:"plans"`
	TailTurns  *uint64             `json:"tail_turns"`
	BeforeTurn *uint32             `json:"before_turn"`
	LimitTurns *uint64             `json:"limit_turns"`
	MaxLines   *uint64             `json:"max_lines"`
	Compact    bool                `json:"compact"`
}

type historyTurn struct {
	ID      string `json:"id"`
	Ordinal uint32 `json:"ordinal"`
	Open    bool   `json:"open"`
}

type historyItem struct {
	ID        string       `json:"id"`
	TurnID    string       `json:"turn_id"`
	ParentID  string       `json:"parent_id"`
	Ordinal   uint32       `json:"ordinal"`
	Open      bool         `json:"open"`
	Lines     uint32       `json:"lines"`
	Candidate *settledItem `json:"candidate"`
}

type historyRequestRef struct {
	TurnID  string `json:"turn_id"`
	Pending bool   `json:"pending"`
}

type historyPage struct {
	Turns        []int             `json:"turns"`
	Items        []historyPageItem `json:"items"`
	Requests     []int             `json:"requests"`
	Plans        []int             `json:"plans"`
	KeepMetadata bool              `json:"keep_metadata"`
	OldestTurn   *uint32           `json:"oldest_turn,omitempty"`
	OlderTurns   int               `json:"older_turns"`
}

type historyPageItem struct {
	Index int         `json:"index"`
	Patch *compaction `json:"patch,omitempty"`
}

type historyIndex struct {
	history  historyRequest
	turns    []int
	item     map[string]int
	byTurn   map[string][]int
	children map[string][]int
	prefix   []uint32
}

func indexHistory(h historyRequest) (historyIndex, error) {
	index := historyIndex{
		history: h, turns: make([]int, len(h.Turns)), item: make(map[string]int, len(h.Items)),
		byTurn: make(map[string][]int, len(h.Turns)), children: map[string][]int{},
		prefix: make([]uint32, len(h.Turns)+1),
	}
	for i := range h.Turns {
		index.turns[i] = i
	}
	slices.SortFunc(index.turns, func(a, b int) int { return cmp.Compare(h.Turns[a].Ordinal, h.Turns[b].Ordinal) })
	turnIDs := make(map[string]bool, len(h.Turns))
	for i, position := range index.turns {
		turn := h.Turns[position]
		if turnIDs[turn.ID] || (i > 0 && h.Turns[index.turns[i-1]].Ordinal == turn.Ordinal) {
			return index, errors.New("ambiguous archived turns")
		}
		turnIDs[turn.ID] = true
	}
	ordinals := make(map[uint32]bool, len(h.Items))
	for i, item := range h.Items {
		if _, exists := index.item[item.ID]; exists || ordinals[item.Ordinal] {
			return index, errors.New("ambiguous archived turn items")
		}
		index.item[item.ID] = i
		ordinals[item.Ordinal] = true
		if item.TurnID != "" {
			index.byTurn[item.TurnID] = append(index.byTurn[item.TurnID], i)
		}
		if item.ParentID != "" {
			index.children[item.ParentID] = append(index.children[item.ParentID], i)
		}
	}
	for i, position := range index.turns {
		highest := index.prefix[i]
		for _, row := range index.byTurn[h.Turns[position].ID] {
			highest = max(highest, h.Items[row].Ordinal)
		}
		index.prefix[i+1] = highest
	}
	return index, nil
}

func (index historyIndex) lineLimitedStart(start, end int, requested uint64) int {
	limit := min(maximumLineBudget, max(requested, minimumLineBudget))
	var lines uint64
	items := 0
	for i := end - 1; i >= start; i-- {
		rows := index.byTurn[index.history.Turns[index.turns[i]].ID]
		var turnLines uint64
		for _, row := range rows {
			turnLines += uint64(index.history.Items[row].Lines)
		}
		nextLines := lines + max(1, turnLines)
		nextItems := items + len(rows)
		if i < end-1 && (nextLines > limit || (index.history.Compact && nextItems > compactLineItems)) {
			return i + 1
		}
		lines, items = nextLines, nextItems
	}
	return start
}

func (index historyIndex) tailStart(cap uint64) int {
	total := len(index.turns)
	h := index.history
	start := max(0, total-int(min(maxTailTurns, max(1, cap))))
	pending := make(map[string]bool, len(h.Requests))
	for _, request := range h.Requests {
		if request.Pending && request.TurnID != "" {
			pending[request.TurnID] = true
		}
	}
	pin := total
	for i, row := range index.turns {
		turn := h.Turns[row]
		if turn.Open || pending[turn.ID] {
			pin = i
			break
		}
	}
	start = min(start, pin)
	if h.MaxLines != nil {
		return min(pin, index.lineLimitedStart(start, total, *h.MaxLines))
	}
	if !h.Compact || total-start <= 2 {
		return start
	}
	items := 0
	for _, row := range index.turns[start:] {
		items += len(index.byTurn[h.Turns[row].ID])
	}
	for start < pin && total-start > 2 && items > compactTailItems {
		items -= len(index.byTurn[h.Turns[index.turns[start]].ID])
		start++
	}
	return start
}

func (h historyRequest) page() (historyPage, error) {
	index, err := indexHistory(h)
	if err != nil {
		return historyPage{}, err
	}
	total := len(index.turns)
	start, end := 0, total
	older := h.BeforeTurn != nil
	if older {
		end = sort.Search(total, func(i int) bool {
			return h.Turns[index.turns[i]].Ordinal >= *h.BeforeTurn
		})
		cap := uint64(defaultBeforeSize)
		if h.LimitTurns != nil {
			cap = *h.LimitTurns
		}
		start = max(0, end-int(min(maxPageTurns, max(1, cap))))
		if end > 0 && h.MaxLines != nil {
			start = index.lineLimitedStart(start, end, *h.MaxLines)
		}
	} else if h.TailTurns != nil && *h.TailTurns > 0 {
		start = index.tailStart(*h.TailTurns)
	} else if h.TailTurns == nil && h.MaxLines != nil {
		start = index.tailStart(maxTailTurns)
	}
	return index.selectPage(start, end, older)
}

func (index historyIndex) selectPage(start, end int, older bool) (historyPage, error) {
	h := index.history
	full := !older && start == 0
	page := historyPage{
		Turns: append([]int{}, index.turns[start:end]...), Items: []historyPageItem{},
		Requests: []int{}, Plans: []int{}, KeepMetadata: !older, OlderTurns: start,
	}
	if !full && start != end {
		page.OldestTurn = &h.Turns[page.Turns[0]].Ordinal
	}
	if older && end == 0 {
		return page, nil
	}

	keptTurns := make(map[string]bool, end-start)
	for _, row := range page.Turns {
		keptTurns[h.Turns[row].ID] = true
	}
	keptItems := make([]bool, len(h.Items))
	for i, row := range h.Items {
		turnless := row.TurnID == ""
		switch {
		case full, keptTurns[row.TurnID], !older && row.Open:
			keptItems[i] = true
		case turnless && older:
			keptItems[i] = (start == 0 || row.Ordinal > index.prefix[start]) && row.Ordinal <= index.prefix[end]
		case turnless:
			keptItems[i] = row.Ordinal > index.prefix[start]
		}
	}
	if !full {
		var parents []int
		for i, kept := range keptItems {
			if kept && h.Items[i].ParentID != "" {
				if parent, ok := index.item[h.Items[i].ParentID]; ok {
					parents = append(parents, parent)
				}
			}
		}
		for _, parent := range parents {
			keptItems[parent] = true
		}
		var children []int
		for i, kept := range keptItems {
			if kept {
				children = append(children, index.children[h.Items[i].ID]...)
			}
		}
		for _, child := range children {
			keptItems[child] = true
		}
	}
	for i, kept := range keptItems {
		if !kept {
			continue
		}
		item := historyPageItem{Index: i}
		if row := h.Items[i]; h.Compact && row.Candidate != nil {
			var err error
			item.Patch, err = row.Candidate.compact()
			if err != nil {
				return historyPage{}, err
			}
		}
		page.Items = append(page.Items, item)
	}
	slices.SortFunc(page.Items, func(a, b historyPageItem) int {
		return cmp.Compare(h.Items[a.Index].Ordinal, h.Items[b.Index].Ordinal)
	})
	for i, r := range h.Requests {
		if full || keptTurns[r.TurnID] || (!older && (r.Pending || r.TurnID == "")) {
			page.Requests = append(page.Requests, i)
		}
	}
	for i, p := range h.Plans {
		if full || keptTurns[p.TurnID] || (!older && p.TurnID == "") {
			page.Plans = append(page.Plans, i)
		}
	}
	return page, nil
}
