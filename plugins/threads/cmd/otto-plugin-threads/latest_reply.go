package main

import (
	"cmp"
	"slices"
	"strings"
)

type latestReplyRequest struct {
	Turns [][]replyPart `json:"turns"`
}

type replyPart struct {
	Ordinal uint32 `json:"ordinal"`
	Text    string `json:"text"`
	Child   bool   `json:"child"`
}

// The runtime sends turns in chronological order and fragments in their
// original projection order. Equal ordinals keep their original order.
func (req latestReplyRequest) text() string {
	for index := len(req.Turns) - 1; index >= 0; index-- {
		turn := req.Turns[index]
		parts := turn[:0]
		for _, part := range turn {
			if !part.Child && strings.TrimSpace(part.Text) != "" {
				parts = append(parts, part)
			}
		}
		if len(parts) == 0 {
			continue
		}
		slices.SortStableFunc(parts, func(a, b replyPart) int {
			return cmp.Compare(a.Ordinal, b.Ordinal)
		})
		text := make([]string, len(parts))
		for index, part := range parts {
			text[index] = part.Text
		}
		return strings.Join(text, "\n\n")
	}
	return ""
}
