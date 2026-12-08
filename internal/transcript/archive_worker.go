package transcript

import (
	"context"
	"errors"
	"slices"
	"strconv"

	"otto/internal/telemetry"
)

type ArchivePageInput struct {
	Base       uint64      `json:"base"`
	Before     *uint64     `json:"before"`
	Limit      int         `json:"limit"`
	ByteBudget uint64      `json:"byte_budget"`
	LineBudget uint64      `json:"line_budget"`
	Turns      [][3]uint64 `json:"turns"`
}

type ArchivePagePlan struct {
	Indices    []int  `json:"indices"`
	Cursor     string `json:"cursor"`
	HasEarlier *bool  `json:"has_earlier"`
}

type ArchivePlanner func(context.Context, ArchivePageInput) (ArchivePagePlan, bool)

var errArchivePageDeclined = errors.New("saved Agents page worker did not provide a valid selection")

// PageFromArchiveWorker shares the existing presenter. Only numeric turn
// bounds leave the host, and all returned indices refer to this exact fold.
func (f Folded) PageFromArchiveWorker(ctx context.Context, before *uint64, limit int, subagents []SubagentMeta, plan ArchivePlanner) (Transcript, bool) {
	if plan == nil || len(f.Turns) == 0 || limit < 1 || limit > 500 || ctx.Err() != nil {
		return Transcript{}, false
	}
	bounds := ArchivePageInput{Before: before, Limit: limit, ByteBudget: PageBytesBudget}
	var selected []FoldedTurn
	// A suffix with one lookbehind is sufficient for the limit and earlier
	// bit. Keep the first turn excluded by the byte or row limit.
	var bytes uint64
	for i := len(f.Turns) - 1; i >= 0; i-- {
		turn := f.Turns[i]
		if before != nil && turn.First >= *before {
			continue
		}
		size := uint64(len(SourceJSON(turn.Turn)))
		selected = append(selected, turn)
		// The Go host's existing archive contract has a byte budget only.
		bounds.Turns = append(bounds.Turns, [3]uint64{turn.First, size, 0})
		bytes += size
		if len(selected) > limit || (len(selected) > 1 && bytes > bounds.ByteBudget) {
			break
		}
	}
	if len(selected) == 0 || ctx.Err() != nil {
		return Transcript{}, false
	}
	slices.Reverse(selected)
	slices.Reverse(bounds.Turns)
	page, err := telemetry.MeasureResult(ctx, "plugin.agents.archive_page", func(work context.Context) (Transcript, error) {
		result, ok := plan(work, bounds)
		if !ok || work.Err() != nil || !matchesArchiveWindow(bounds, result) {
			return Transcript{}, errArchivePageDeclined
		}
		start := result.Indices[0]
		return f.selectedPage(selected[start:], result.Cursor, *result.HasEarlier, subagents), nil
	})
	return page, err == nil
}

func matchesArchiveWindow(input ArchivePageInput, result ArchivePagePlan) bool {
	count := len(result.Indices)
	if count == 0 || count > input.Limit || count > len(input.Turns) || result.HasEarlier == nil {
		return false
	}
	start := len(input.Turns) - count
	if *result.HasEarlier != (start > 0) || result.Cursor != strconv.FormatUint(input.Turns[start][0], 10) {
		return false
	}
	var bytes uint64
	for offset, index := range result.Indices {
		if index != start+offset {
			return false
		}
		bytes += input.Turns[index][1]
	}
	if count > 1 && bytes > input.ByteBudget {
		return false
	}
	return count == input.Limit || start == 0 || bytes+input.Turns[start-1][1] > input.ByteBudget
}
