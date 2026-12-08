package main

import (
	"errors"
	"math"
)

type timelineRequest struct {
	historyRequest
	MessageLines []messageLineInput `json:"message_lines"`
}

type messageLineInput struct {
	Index       int    `json:"index"`
	TextBytes   uint64 `json:"text_bytes"`
	Newlines    uint64 `json:"newlines"`
	Attachments uint64 `json:"attachments"`
}

func (req timelineRequest) page() (historyPage, error) {
	const maxItems = 4096
	if req.BeforeTurn == nil || req.MaxLines == nil || !req.Compact ||
		len(req.Items) > maxItems || len(req.Turns) > maxItems || len(req.MessageLines) == 0 || len(req.MessageLines) > len(req.Items) {
		return historyPage{}, errors.New("invalid archived timeline request")
	}
	previous := -1
	for _, message := range req.MessageLines {
		index := message.Index
		if index <= previous || index >= len(req.Items) || req.Items[index].Lines != 0 ||
			message.TextBytes > math.MaxUint32 || message.Newlines > message.TextBytes ||
			message.Attachments > math.MaxUint32 {
			return historyPage{}, errors.New("invalid timeline message line counts")
		}
		lines := 1 + message.Newlines + message.TextBytes/100 + message.Attachments
		if lines > math.MaxUint32 {
			return historyPage{}, errors.New("timeline message line count exceeds history bounds")
		}
		req.Items[index].Lines = uint32(lines)
		previous = index
	}
	return req.historyRequest.page()
}
