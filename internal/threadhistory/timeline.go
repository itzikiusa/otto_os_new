package threadhistory

import (
	"bytes"
	"context"
	"encoding/json"
	"sort"
	"strconv"
	"strings"
)

// TimelinePlanner receives one worker input with request-local row aliases.
// It returns the worker output object. It has no authorization or DB access.
type TimelinePlanner func(context.Context, []byte) (json.RawMessage, error)

const maxWorkerTimelineRows = 4096

type timelineMessage struct {
	Index       int `json:"index"`
	TextBytes   int `json:"text_bytes"`
	Newlines    int `json:"newlines"`
	Attachments int `json:"attachments"`
}

type workerTimeline struct {
	historyRequest
	Messages []timelineMessage `json:"message_lines"`
}

type timelineCounts struct{ lines, items uint64 }

func (p *savedProjection) tryTimeline(ctx context.Context, opts Options) (historyPage, bool) {
	if opts.PlanOlder == nil || !opts.Compact || opts.BeforeTurn == nil || opts.MaxLines == nil ||
		len(p.turns) == 0 || len(p.turns) > maxWorkerTimelineRows ||
		len(p.items) == 0 || len(p.items) > maxWorkerTimelineRows ||
		len(p.requests) != 0 || len(p.plans) != 0 {
		return historyPage{}, false
	}
	req := workerTimeline{historyRequest: historyRequest{
		BeforeTurn: opts.BeforeTurn, LimitTurns: opts.LimitTurns, MaxLines: opts.MaxLines, Compact: true,
		Turns: make([]historyTurn, len(p.turns)), Items: make([]historyItem, len(p.items)),
	}}
	turnByID := make(map[string]int, len(p.turns))
	counts := make([]timelineCounts, len(p.turns))
	for i, row := range p.turns {
		_, duplicate := turnByID[row.ID]
		// Late updates and ambiguous ordinals stay on the established reader.
		if duplicate || (i > 0 && row.Ordinal <= p.turns[i-1].Ordinal) ||
			row.Status == "pending" || row.Status == "running" {
			return historyPage{}, false
		}
		turnByID[row.ID] = i
		req.Turns[i] = historyTurn{ID: strconv.Itoa(i), Ordinal: row.Ordinal}
	}
	itemTurns := make([]int, len(p.items))
	for i, row := range p.items {
		turn, ok := turnByID[row.TurnID]
		if !ok || row.ParentID != "" || !row.settled() ||
			(row.Kind != "user_message" && row.Kind != "assistant_message") ||
			(i > 0 && row.Ordinal <= p.items[i-1].Ordinal) {
			return historyPage{}, false
		}
		attachmentCount := len(row.Attachments)
		if row.Kind == "assistant_message" {
			attachmentCount = 0 // the existing line model counts only user attachments
		}
		length, lines := len(row.Text), strings.Count(row.Text, "\n")
		req.Items[i] = historyItem{ID: strconv.Itoa(i), TurnID: req.Turns[turn].ID, Ordinal: row.Ordinal}
		req.Messages = append(req.Messages, timelineMessage{i, length, lines, attachmentCount})
		itemTurns[i] = turn
		counts[turn].lines += 1 + uint64(length/100) + uint64(lines) + uint64(attachmentCount)
		counts[turn].items++
	}
	for i := range counts {
		counts[i].lines = max(counts[i].lines, 1)
	}
	wire, err := json.Marshal(struct {
		Timeline workerTimeline `json:"history_timeline"`
	}{req})
	if err != nil {
		return historyPage{}, false
	}
	raw, err := opts.PlanOlder(ctx, wire)
	if err != nil {
		return historyPage{}, false
	}
	var page historyPage
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&page); err != nil ||
		!validTimelinePage(req.historyRequest, page, counts, itemTurns) {
		return historyPage{}, false
	}
	return page, true
}

func validTimelinePage(h historyRequest, page historyPage, counts []timelineCounts, itemTurns []int) bool {
	if page.KeepMetadata || page.Turns == nil || page.Items == nil || page.Requests == nil || page.Plans == nil ||
		len(page.Requests) != 0 || len(page.Plans) != 0 {
		return false
	}
	end := sort.Search(len(h.Turns), func(i int) bool { return h.Turns[i].Ordinal >= *h.BeforeTurn })
	start := page.OlderTurns
	if end == 0 {
		return start == 0 && page.OldestTurn == nil && len(page.Turns) == 0 && len(page.Items) == 0
	}
	limit := uint64(defaultBeforeSize)
	if h.LimitTurns != nil {
		limit = *h.LimitTurns
	}
	lower := max(0, end-int(min(maxPageTurns, max(1, limit))))
	if start < lower || start >= end || len(page.Turns) != end-start ||
		page.OldestTurn == nil || *page.OldestTurn != h.Turns[start].Ordinal {
		return false
	}

	var lines, items uint64
	for i, selected := range page.Turns {
		if selected != start+i {
			return false
		}
		lines += counts[selected].lines
		items += counts[selected].items
	}
	budget := min(maximumLineBudget, max(*h.MaxLines, minimumLineBudget))
	if end-start > 1 && (lines > budget || items > compactLineItems) {
		return false
	}
	// Verify the worker chose the maximal suffix. The newest eligible
	// turn is retained on its own even when it exceeds the budget.
	if start > lower && lines+counts[start-1].lines <= budget && items+counts[start-1].items <= compactLineItems {
		return false
	}
	if uint64(len(page.Items)) != items {
		return false
	}
	next := 0
	for i, turn := range itemTurns {
		if turn < start || turn >= end {
			continue
		}
		item := page.Items[next]
		if item.Index != i || item.Patch != nil {
			return false
		}
		next++
	}
	return true
}
