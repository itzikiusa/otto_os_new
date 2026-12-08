// Package browserstate computes tab and history decisions for the Browser host.
package browserstate

import "strings"

const maxTitleChars = 300

type TabPatch struct {
	Mode         string  `json:"mode"`
	CurrentTitle string  `json:"current_title"`
	Navigate     bool    `json:"navigate"`
	Title        *string `json:"title"`
}

type TabPlan struct {
	Title            *string `json:"title"`
	FetchReaderTitle bool    `json:"fetch_reader_title"`
}

func PlanTabPatch(in TabPatch) TabPlan {
	if in.Title != nil {
		title := strings.Join(strings.Fields(*in.Title), " ")
		chars := 0
		for index := range title {
			if chars == maxTitleChars {
				title = title[:index]
				break
			}
			chars++
		}
		if title != "" {
			return TabPlan{Title: &title}
		}
	}
	if !in.Navigate {
		return TabPlan{}
	}
	if in.Mode == "reader" {
		return TabPlan{FetchReaderTitle: true}
	}
	return TabPlan{Title: &in.CurrentTitle}
}

type History struct {
	Index      int64  `json:"index"`
	EntryCount int64  `json:"entry_count"`
	Direction  string `json:"direction"`
}

type HistoryProjection struct {
	CanGoBack    bool   `json:"can_go_back"`
	CanGoForward bool   `json:"can_go_forward"`
	Target       *int64 `json:"target"`
}

func ProjectHistory(in History) HistoryProjection {
	result := HistoryProjection{
		CanGoBack:    in.Index > 0,
		CanGoForward: in.Index < in.EntryCount-1,
	}
	var target int64
	switch in.Direction {
	case "back":
		if in.Index <= 0 || in.Index > in.EntryCount {
			return result
		}
		target = in.Index - 1
	case "forward":
		if in.Index < -1 || !result.CanGoForward {
			return result
		}
		target = in.Index + 1
	default:
		return result
	}
	result.Target = &target
	return result
}
