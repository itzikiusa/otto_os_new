package threadhistory

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf8"
)

type itemKind string

const (
	fileChange       itemKind = "file_change"
	commandExecution itemKind = "command_execution"
	dynamicTool      itemKind = "dynamic_tool"
	reasoning        itemKind = "reasoning"
	subagent         itemKind = "subagent"
)

// The host sends only fields that determine whether a settled item needs
// compaction. Full tool output, diffs, images and open items stay in the host.
type settledItem struct {
	Kind      itemKind        `json:"kind"`
	HasDetail bool            `json:"has_detail"`
	HasPrompt bool            `json:"has_prompt"`
	Input     json.RawMessage `json:"input"`
	ToolName  string          `json:"tool_name"`
	Text      string          `json:"text"`
	Output    *string         `json:"output"`
}

type compaction struct {
	Kind   itemKind `json:"kind"`
	Input  *string  `json:"input,omitempty"`
	Output *string  `json:"output,omitempty"`
	Text   *string  `json:"text,omitempty"`
}

func (item settledItem) compact() (*compaction, error) {
	const commandLimit = 240
	const reasoningLimit = 600
	const reasoningPreview = 560
	const subagentPreview = 200

	switch item.Kind {
	case fileChange:
		if item.HasDetail {
			return &compaction{Kind: fileChange}, nil
		}
	case commandExecution:
		var input string
		if err := json.Unmarshal(item.Input, &input); err != nil {
			return nil, errors.New("invalid transcript command")
		}
		if len(input) > commandLimit {
			input = truncate(input, commandLimit)
			return &compaction{Kind: commandExecution, Input: &input}, nil
		}
		if item.HasDetail {
			return &compaction{Kind: commandExecution}, nil
		}
	case dynamicTool:
		if isThreadLink(item.ToolName) {
			return nil, nil
		}
		if item.HasDetail {
			return &compaction{Kind: dynamicTool}, nil
		}
		large, err := inputExceeds(item.Input, 256)
		if err != nil {
			return nil, err
		}
		if large {
			return &compaction{Kind: dynamicTool}, nil
		}
	case reasoning:
		if len(item.Text) > reasoningLimit {
			preview := utf8Prefix(item.Text, reasoningPreview)
			fences := 0
			for line := range strings.SplitSeq(preview, "\n") {
				if strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") {
					fences++
				}
			}
			if fences%2 == 1 {
				preview += "\n```"
			}
			return &compaction{Kind: reasoning, Text: &preview}, nil
		}
	case subagent:
		var preview *string
		if item.Output != nil {
			for line := range strings.SplitSeq(*item.Output, "\n") {
				if line = strings.TrimSpace(line); line != "" {
					short := truncate(line, subagentPreview)
					preview = &short
					break
				}
			}
		}
		large := item.Output != nil && (preview == nil || *preview != strings.TrimSpace(*item.Output))
		if item.HasPrompt || large {
			return &compaction{Kind: subagent, Output: preview}, nil
		}
	default:
		return nil, errors.New("unsupported transcript item kind")
	}
	return nil, nil
}

func utf8Prefix(s string, limit int) string {
	end := min(len(s), limit)
	for end < len(s) && !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end]
}

func truncate(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	return utf8Prefix(s, limit) + "…"
}

func isThreadLink(name string) bool {
	bare := name[strings.LastIndexAny(name, "._")+1:]
	if i := strings.LastIndex(name, "otto_"); i != -1 {
		bare = name[i+len("otto_"):]
	} else if i := strings.LastIndex(name, "otto."); i != -1 {
		bare = name[i+len("otto."):]
	}
	switch bare {
	case "thread_open", "open_session", "thread_message", "thread_read":
		return true
	}
	return false
}

func inputExceeds(raw json.RawMessage, budget int) (bool, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var input any
	if err := decoder.Decode(&input); err != nil {
		return false, errors.New("invalid transcript tool input")
	}
	consumeBudget(input, &budget)
	return budget < 0, nil
}

func consumeBudget(value any, budget *int) {
	if *budget < 0 {
		return
	}
	switch value := value.(type) {
	case nil, bool:
		*budget -= 5
	case json.Number:
		*budget -= len(value)
	case string:
		*budget -= len(value) + 2
	case []any:
		*budget -= 2
		for _, v := range value {
			consumeBudget(v, budget)
			if *budget < 0 {
				return
			}
		}
	case map[string]any:
		*budget -= 2
		for key, v := range value {
			*budget -= len(key) + 3
			consumeBudget(v, budget)
			if *budget < 0 {
				return
			}
		}
	}
}
