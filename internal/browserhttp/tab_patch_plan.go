package browserhttp

import (
	"context"
	"strings"

	"otto/internal/browser"
)

// TabPatchFacts contains only the data needed by the saved tab projection.
// Authorization, the target URL, credentials, and live state stay on the host.
type TabPatchFacts struct {
	Mode         string  `json:"mode"`
	CurrentTitle string  `json:"current_title"`
	Navigate     bool    `json:"navigate"`
	Title        *string `json:"title"`
}

type TabPatchPlan struct {
	Title            *string `json:"title"`
	FetchReaderTitle bool    `json:"fetch_reader_title"`
}

type TabPatchPlanner func(context.Context, TabPatchFacts) (TabPatchPlan, bool)

func (h *Handler) planTabPatch(ctx context.Context, facts TabPatchFacts) TabPatchPlan {
	hasTitle := facts.Title != nil && strings.TrimSpace(*facts.Title) != ""
	if !facts.Navigate && !hasTitle {
		return TabPatchPlan{}
	}
	// The worker only needs the stored title when live navigation preserves it.
	if hasTitle || facts.Mode == "reader" {
		facts.CurrentTitle = ""
	}
	if h.o.PlanTabPatch != nil {
		if plan, ok := h.o.PlanTabPatch(ctx, facts); ok && validTabPatchPlan(facts, hasTitle, plan) {
			return plan
		}
	}
	switch {
	case hasTitle:
		title := browser.CleanTitle(*facts.Title)
		return TabPatchPlan{Title: &title}
	case facts.Mode == "reader":
		return TabPatchPlan{FetchReaderTitle: true}
	default:
		return TabPatchPlan{Title: &facts.CurrentTitle}
	}
}

func validTabPatchPlan(facts TabPatchFacts, hasTitle bool, plan TabPatchPlan) bool {
	if hasTitle {
		return !plan.FetchReaderTitle && plan.Title != nil && *plan.Title != "" &&
			browser.CleanTitle(*plan.Title) == *plan.Title
	}
	if facts.Mode == "reader" {
		return facts.Navigate && plan.FetchReaderTitle && plan.Title == nil
	}
	return facts.Navigate && !plan.FetchReaderTitle && plan.Title != nil && *plan.Title == facts.CurrentTitle
}
