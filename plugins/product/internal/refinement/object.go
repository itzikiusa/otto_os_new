// Package refinement handles the bounded structured reply from Product story Chat.
package refinement

import (
	"encoding/json"
	"io"
	"strconv"
	"strings"
	"unicode/utf8"
)

const MaxReplyBytes = 16 * 1024

// Turn describes a proposal. The caller decides whether it may persist it.
type Turn struct {
	Reply          string            `json:"reply"`
	UpdatedStoryMD *string           `json:"updated_story_md"`
	Title          *string           `json:"title"`
	Summary        *string           `json:"summary"`
	Actions        []json.RawMessage `json:"actions"`
}

// Parse interprets a complete structured reply. The host parses richer reply
// shapes and JSON forms for which this worker cannot use lossless decoding.
func Parse(raw string) *Turn {
	if len(raw) > MaxReplyBytes || !utf8.ValidString(raw) || strings.Contains(raw, "```json") || strings.Contains(raw, `\u`) {
		return nil
	}
	objectText := strings.TrimSpace(raw)
	if !strings.HasPrefix(objectText, "{") || !supportedJSON(objectText) {
		return nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(objectText), &fields); err != nil {
		return nil
	}
	reply := stringValue(fields["reply"])
	if reply == nil {
		return nil
	}
	turn := Turn{
		Reply:          *reply,
		UpdatedStoryMD: nonblank(fields["updated_story_md"]),
		Summary:        nonblank(fields["summary"]),
		Actions:        make([]json.RawMessage, 0),
	}
	var actions []json.RawMessage
	if err := json.Unmarshal(fields["actions"], &actions); err != nil {
		return &turn // absent or non-array, like the native parser
	}
	seenDraft := false
	for _, action := range actions {
		var card map[string]json.RawMessage
		if err := json.Unmarshal(action, &card); err != nil {
			continue
		}
		kind := stringValue(card["type"])
		if kind == nil {
			continue
		}
		switch *kind {
		case "apply_draft":
			if !seenDraft && turn.UpdatedStoryMD == nil {
				turn.UpdatedStoryMD = nonblank(card["body_md"])
				if turn.UpdatedStoryMD != nil {
					turn.Title = nonblank(card["title"])
				}
			}
			seenDraft = true
		case "add_questions", "add_notes", "create_canvas":
			turn.Actions = append(turn.Actions, action)
		}
	}
	return &turn
}

// Stay below serde_json's nesting limit and accept only unambiguous integer
// tokens. RawMessage preserves card fields verbatim for the host's Value parser.
func supportedJSON(text string) bool {
	decoder := json.NewDecoder(strings.NewReader(text))
	decoder.UseNumber()
	depth := 0
	for {
		token, err := decoder.Token()
		if err != nil {
			return err == io.EOF && depth == 0
		}
		switch value := token.(type) {
		case json.Delim:
			switch value {
			case '{', '[':
				depth++
				if depth > 32 {
					return false
				}
			case '}', ']':
				depth--
			}
		case json.Number:
			if _, err := strconv.ParseInt(value.String(), 10, 64); err != nil || value.String() == "-0" {
				return false
			}
		}
	}
}

func stringValue(value json.RawMessage) *string {
	var text *string
	if err := json.Unmarshal(value, &text); err != nil {
		return nil
	}
	return text
}

func nonblank(value json.RawMessage) *string {
	text := stringValue(value)
	if text == nil || strings.TrimSpace(*text) == "" {
		return nil
	}
	return text
}
