package improve

import (
	"otto/internal/serdejson"
	"otto/internal/transcript"
	"strings"
)

const PerSessionTextCap = 4000

// SessionDigest contains only bounded recent evidence; raw transcripts are not
// persisted by the improvement engine.
type SessionDigest struct {
	SessionID  string
	Title      string
	Turns      uint64
	SkillsUsed []string
	ToolErrors uint64
	Text       string
}

func DigestFromJSONL(sessionID, title, body string) SessionDigest {
	return DigestForProvider(sessionID, title, transcript.ProviderClaude, body)
}

func DigestForProvider(sessionID, title string, provider transcript.Provider, body string) SessionDigest {
	records := []any{}
	// Source str.lines includes a valid final record without a newline. Do not
	// use the incremental transcript reader, which deliberately omits that tail.
	for _, line := range strings.Split(body, "\n") {
		if _, err := serdejson.ParseValue([]byte(line)); err != nil {
			continue
		}
		v := transcript.ParseLine(line)
		if provider == transcript.ProviderClaude {
			if object, ok := v.(map[string]any); ok {
				if _, present := object["type"]; !present {
					if role, ok := digestAt(digestAt(v, "message"), "role").(string); ok {
						object["type"] = role
					}
				}
			}
		}
		records = append(records, v)
	}
	folded := transcript.Fold(provider, records, transcript.FoldOpts{})
	d := SessionDigest{SessionID: sessionID, Title: title, Turns: uint64(len(folded.Turns)), SkillsUsed: []string{}}
	userText, assistantText := "", ""
	for _, turn := range folded.Turns {
		user := turn.Turn.Role == transcript.RoleUser
		role := "ASSISTANT"
		if user {
			role = "USER"
		}
		for _, block := range turn.Turn.Blocks {
			switch block.Kind {
			case "text":
				if user {
					CollectSkillMentions(block.MD, &d.SkillsUsed)
					appendRecent(&userText, "\n"+role+": "+block.MD)
				} else {
					appendRecent(&assistantText, "\n"+role+": "+block.MD)
				}
			case "tool_call":
				if block.Name == "Skill" {
					if skill, ok := digestAt(block.Input, "skill").(string); ok {
						addSkill(&d.SkillsUsed, skill)
					}
				}
				if block.Name == "ToolSearch" {
					if query, ok := digestAt(block.Input, "query").(string); ok && strings.HasPrefix(query, "select:") {
						for _, name := range strings.Split(strings.TrimPrefix(query, "select:"), ",") {
							addSkill(&d.SkillsUsed, strings.TrimSpace(name))
						}
					}
				}
				if block.Result != nil && !block.Result.OK {
					d.ToolErrors++
				}
			}
		}
	}
	if provider == transcript.ProviderClaude {
		d.ToolErrors = 0
		for _, v := range records {
			blocks, _ := digestAt(digestAt(v, "message"), "content").([]any)
			count := uint64(0)
			for _, block := range blocks {
				if digestAt(block, "type") == "tool_result" && digestAt(block, "is_error") == true {
					count++
				}
				if digestAt(block, "name") == "Skill" {
					if skill, ok := digestAt(digestAt(block, "input"), "skill").(string); ok {
						addSkill(&d.SkillsUsed, skill)
					}
				}
			}
			if digestAt(digestAt(v, "toolUseResult"), "is_error") == true && count == 0 {
				count = 1
			}
			d.ToolErrors += count
		}
	}
	switch {
	case userText == "":
		d.Text = assistantText
	case assistantText == "":
		d.Text = userText
	default:
		d.Text = tailChars(userText, 2500) + tailChars(assistantText, 1500)
	}
	return d
}
func digestAt(v any, key string) any { object, _ := v.(map[string]any); return object[key] }
func tailChars(text string, cap int) string {
	runes := []rune(text)
	if len(runes) > cap {
		runes = runes[len(runes)-cap:]
	}
	return string(runes)
}
func appendRecent(buf *string, text string) {
	*buf = tailChars(*buf+tailChars(text, PerSessionTextCap), PerSessionTextCap)
}
