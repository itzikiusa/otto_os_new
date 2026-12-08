package threadhistory

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
)

const savedHistoryItem = `SELECT payload_json FROM agent_runtime_entities
	WHERE session_id = ? AND kind = 'turn_item' AND entity_id = ?`

// ReadItem returns the original saved item from the caller's authorized read transaction.
func ReadItem(ctx context.Context, tx *sql.Tx, id, itemID string) (json.RawMessage, error) {
	var raw []byte
	if err := tx.QueryRowContext(ctx, savedHistoryItem, id, itemID).Scan(&raw); err != nil {
		return nil, err
	}
	var item savedItem
	if err := json.Unmarshal(raw, &item); err != nil {
		return nil, err
	}
	if item.ID != itemID || !knownItemKind(item.Kind) {
		return nil, errors.New("invalid saved turn item")
	}
	return raw, nil
}

type savedItem struct {
	savedEntity
	Kind        itemKind          `json:"type"`
	ParentID    string            `json:"parent_item_id"`
	Text        string            `json:"text"`
	Streaming   bool              `json:"streaming"`
	Error       string            `json:"error"`
	Input       json.RawMessage   `json:"input"`
	Output      *string           `json:"output"`
	ToolName    string            `json:"tool_name"`
	Prompt      *string           `json:"prompt"`
	Attachments []json.RawMessage `json:"attachments"`
	Steps       []json.RawMessage `json:"steps"`
	Explanation string            `json:"explanation"`
	Diff        *string           `json:"diff_str"`
	Old         *string           `json:"old_str"`
	New         *string           `json:"new_str"`
	Images      []json.RawMessage `json:"images"`
	Patterns    []json.RawMessage `json:"patterns"`
	Options     []json.RawMessage `json:"options"`
	Reason      string            `json:"reason"`
	Message     string            `json:"message"`
	Failure     struct {
		Message string `json:"message"`
	} `json:"failure"`
}

func knownItemKind(kind itemKind) bool {
	switch kind {
	case "user_message", "assistant_message", reasoning, "todo_list", fileChange, commandExecution,
		dynamicTool, "web_search", "approval_request", "session_boundary", "system_notice", subagent, "error":
		return true
	}
	return false
}

func (i savedItem) open() bool {
	switch i.Status {
	case "idle", "pending", "running", "waiting":
		return true
	}
	return false
}

func (i savedItem) settled() bool {
	return !i.open() && !((i.Kind == reasoning || i.Kind == "assistant_message") && i.Streaming)
}

func (i savedItem) candidate() *settledItem {
	if !i.settled() {
		return nil
	}
	c := &settledItem{Kind: i.Kind}
	switch i.Kind {
	case fileChange:
		c.HasDetail = i.Diff != nil || i.Old != nil || i.New != nil
	case commandExecution:
		c.Input, c.HasDetail = i.Input, i.Output != nil
	case dynamicTool:
		c.ToolName, c.Input, c.HasDetail = i.ToolName, i.Input, i.Output != nil || len(i.Images) > 0
		if len(c.Input) == 0 {
			c.Input = json.RawMessage("null")
		}
	case reasoning:
		c.Text = i.Text
	case subagent:
		c.HasPrompt, c.Output = i.Prompt != nil, i.Output
	default:
		return nil
	}
	return c
}

func (i savedItem) render(patch *compaction) (json.RawMessage, error) {
	if patch == nil {
		return i.raw, nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(i.raw, &fields); err != nil {
		return nil, err
	}
	fields["detail_omitted"] = json.RawMessage("true")
	switch patch.Kind {
	case fileChange:
		delete(fields, "diff_str")
		delete(fields, "old_str")
		delete(fields, "new_str")
	case commandExecution:
		delete(fields, "output")
		if patch.Input != nil {
			fields["input"], _ = json.Marshal(*patch.Input)
		}
	case dynamicTool:
		fields["input"] = json.RawMessage("null")
		delete(fields, "output")
		delete(fields, "images")
	case reasoning:
		fields["text"], _ = json.Marshal(*patch.Text)
	case subagent:
		delete(fields, "prompt")
		delete(fields, "output")
		if patch.Output != nil {
			fields["output"], _ = json.Marshal(*patch.Output)
		}
	}
	return json.Marshal(fields)
}

func textLines(s string) int {
	if s == "" {
		return 0
	}
	return 1 + strings.Count(s, "\n") + len(s)/100
}

func optionalLines(text *string) int {
	if text == nil {
		return 0
	}
	return textLines(*text)
}

// The line budget follows the native saved-history view, including compact
// tool rows, UTF-8 byte counts and attachments.
func (i savedItem) lines(compact bool) int {
	small := compact && i.settled()
	errLines := textLines(i.Error)
	switch i.Kind {
	case "user_message":
		return max(1, textLines(i.Text)) + len(i.Attachments)
	case "assistant_message", reasoning:
		return max(1, textLines(i.Text))
	case "todo_list":
		return 1 + len(i.Steps) + textLines(i.Explanation)
	case fileChange:
		if small {
			return 2 + errLines
		}
		return 1 + optionalLines(i.Diff) + optionalLines(i.Old) + optionalLines(i.New) + errLines
	case commandExecution:
		if small {
			return 2 + errLines
		}
		var input string
		_ = json.Unmarshal(i.Input, &input)
		return max(1, textLines(input)) + optionalLines(i.Output) + errLines
	case dynamicTool:
		if small {
			return 2 + len(i.Images) + errLines
		}
		var input *string
		_ = json.Unmarshal(i.Input, &input)
		lines := 1
		if input != nil {
			lines = textLines(*input)
		}
		return 2 + lines + optionalLines(i.Output) + len(i.Images) + errLines
	case "web_search":
		return 1 + min(8, len(i.Patterns))
	case "approval_request":
		return 1 + len(i.Options) + optionalLines(i.Prompt) + textLines(i.Reason)
	case "system_notice":
		return max(1, textLines(i.Message))
	case subagent:
		if small {
			return 2 + min(12, optionalLines(i.Output)) + errLines
		}
		return 2 + optionalLines(i.Prompt) + optionalLines(i.Output) + errLines
	case "error":
		return max(1, textLines(i.Failure.Message))
	default:
		return 1
	}
}
