package transcript

import (
	"encoding/json"
	"otto/internal/chronotime"
	"strconv"
	"strings"
)

type TaskKind string

const (
	TaskAgent TaskKind = "agent"
	TaskBash  TaskKind = "bash"
)

type PendingTask struct {
	ID          string
	Kind        TaskKind
	Description string
	SinceLine   uint64
}
type ClaudeScan struct {
	CompletedTurns          uint64
	LastTurnText            *string
	LastMessageAt           *chronotime.Time
	TailIsAssistantEndTurn  bool
	TailEvidenceIsQueueOnly bool
	Pending                 []PendingTask
	Notified                map[string]string
	APIError                *string
	NotifiedAt              map[string]chronotime.Time
	LastUserText            *string
	UserTurns               uint64
	CompletedBeforeLastUser uint64
}
type ClaudeScanState struct {
	scan                                                                ClaudeScan
	line                                                                uint64
	tailEndTurn, postEndTurnQueueOnly, sawQueueAfterEndTurn, sawMessage bool
}

func (s *ClaudeScanState) init() {
	if s.scan.Pending == nil {
		s.scan.Pending = []PendingTask{}
	}
	if s.scan.Notified == nil {
		s.scan.Notified = map[string]string{}
	}
	if s.scan.NotifiedAt == nil {
		s.scan.NotifiedAt = map[string]chronotime.Time{}
	}
}
func (s *ClaudeScanState) View() ClaudeScan {
	s.init()
	out := s.scan
	out.Pending = append([]PendingTask{}, s.scan.Pending...)
	out.Notified = map[string]string{}
	for k, v := range s.scan.Notified {
		out.Notified[k] = v
	}
	out.NotifiedAt = map[string]chronotime.Time{}
	for k, v := range s.scan.NotifiedAt {
		out.NotifiedAt[k] = v
	}
	out.TailIsAssistantEndTurn = s.tailEndTurn
	out.TailEvidenceIsQueueOnly = s.postEndTurnQueueOnly && s.sawQueueAfterEndTurn
	return out
}
func (s *ClaudeScanState) TailOpen() *bool {
	if !s.sawMessage {
		return nil
	}
	v := !s.tailEndTurn
	return &v
}
func (s *ClaudeScanState) FeedLine(line string) {
	s.init()
	index := s.line
	s.line++
	line = strings.TrimSpace(line)
	if line == "" {
		return
	}
	v := ParseLine(line)
	if s.scan.APIError == nil {
		s.scan.APIError = apiErrorText(v)
	}
	if boolean(at(v, "isSidechain")) {
		return
	}
	if prompt := UserPromptText(v); prompt != nil {
		s.scan.LastUserText = prompt
		s.scan.UserTurns++
		s.scan.CompletedBeforeLastUser = s.scan.CompletedTurns
	}
	ts := ParseTimestamp(text(at(v, "timestamp")))
	kind := text(at(v, "type"))
	msg := at(v, "message")
	role := text(at(msg, "role"))
	if role == "user" || role == "assistant" {
		s.sawMessage = true
		if ts != nil {
			s.scan.LastMessageAt = ts
		}
		var endText *string
		if role == "assistant" && text(at(msg, "stop_reason")) == "end_turn" {
			endText = assistantText(msg)
		}
		if endText != nil {
			s.scan.CompletedTurns++
			s.scan.LastTurnText = endText
			s.tailEndTurn = true
			s.postEndTurnQueueOnly = true
			s.sawQueueAfterEndTurn = false
		} else {
			s.tailEndTurn = false
			s.postEndTurnQueueOnly = false
		}
	}
	if result := at(v, "toolUseResult"); result != nil {
		if text(at(result, "status")) == "async_launched" {
			if id := taskID(at(result, "agentId")); id != "" {
				description := "sub-agent"
				if value, ok := at(result, "description").(string); ok {
					description = TruncateChars(value, 80)
				}
				s.pushPending(id, TaskAgent, description, index)
			}
		}
		if id := taskID(at(result, "backgroundTaskId")); id != "" {
			description := "background task"
			if value, ok := at(result, "command").(string); ok {
				description = TruncateChars(value, 80)
			}
			s.pushPending(id, TaskBash, description, index)
		}
		if id := taskID(at(result, "resumedAgentId")); id != "" {
			delete(s.scan.Notified, id)
			delete(s.scan.NotifiedAt, id)
			s.pushPending(id, TaskAgent, "resumed sub-agent", index)
		}
		if strings.HasPrefix(text(at(result, "message")), "Successfully stopped task") {
			if id := taskID(at(result, "task_id")); id != "" {
				s.clearPending(id)
				s.scan.Notified[id] = "stopped"
				if ts != nil {
					s.scan.NotifiedAt[id] = *ts
				}
			}
		}
	}
	notes := FindTaskNotifications(line)
	queue := kind == "queue-operation"
	for _, note := range notes {
		s.clearPending(note[0])
		s.scan.Notified[note[0]] = note[1]
		if ts != nil {
			s.scan.NotifiedAt[note[0]] = *ts
		}
	}
	if len(notes) > 0 {
		removed := queue && text(at(v, "operation")) == "remove"
		if !removed && kind != "attachment" {
			s.tailEndTurn = false
			if !queue {
				s.postEndTurnQueueOnly = false
			}
		}
	}
	if queue {
		s.sawQueueAfterEndTurn = true
	}
}
func (s *ClaudeScanState) pushPending(id string, kind TaskKind, description string, index uint64) {
	for _, p := range s.scan.Pending {
		if p.ID == id {
			return
		}
	}
	s.scan.Pending = append(s.scan.Pending, PendingTask{ID: id, Kind: kind, Description: description, SinceLine: index})
}
func (s *ClaudeScanState) clearPending(id string) {
	out := s.scan.Pending[:0]
	for _, p := range s.scan.Pending {
		if p.ID != id {
			out = append(out, p)
		}
	}
	s.scan.Pending = out
}
func ScanClaude(jsonl string) ClaudeScan {
	var state ClaudeScanState
	eachLine(jsonl, state.FeedLine)
	return state.View()
}
func TailOpen(provider, text string) *bool {
	switch provider {
	case "claude":
		var state ClaudeScanState
		eachLine(text, state.FeedLine)
		return state.TailOpen()
	case "codex":
		var scan CodexScan
		eachLine(text, func(line string) { FeedCodexLine(&scan, line, nil) })
		return scan.TailOpen()
	default:
		return nil
	}
}
func IsMetaLine(v any) bool { return boolean(at(v, "isMeta")) || boolean(at(v, "isCompactSummary")) }
func UserPromptText(v any) *string {
	if IsMetaLine(v) {
		return nil
	}
	msg := at(v, "message")
	if text(at(msg, "role")) != "user" {
		return nil
	}
	var body string
	switch content := at(msg, "content").(type) {
	case string:
		body = content
	case []any:
		parts := []string{}
		for _, b := range content {
			if text(at(b, "type")) == "text" {
				if value, ok := at(b, "text").(string); ok && value != "" {
					parts = append(parts, value)
				}
			}
		}
		body = strings.Join(parts, "\n")
	default:
		return nil
	}
	return nonempty(strings.TrimSpace(body))
}
func assistantText(msg any) *string {
	blocks, ok := at(msg, "content").([]any)
	if !ok {
		return nil
	}
	parts := []string{}
	for _, block := range blocks {
		if text(at(block, "type")) == "text" {
			if value, ok := at(block, "text").(string); ok && value != "" {
				parts = append(parts, value)
			}
		}
	}
	return nonempty(strings.TrimSpace(strings.Join(parts, "\n")))
}
func apiErrorText(v any) *string {
	if !boolean(at(v, "isApiErrorMessage")) {
		return nil
	}
	msg := at(v, "message")
	if text(at(msg, "role")) != "assistant" {
		return nil
	}
	blocks, _ := at(msg, "content").([]any)
	for _, b := range blocks {
		if text(at(b, "type")) == "text" {
			if v := nonempty(strings.TrimSpace(text(at(b, "text")))); v != nil {
				return v
			}
		}
	}
	return nil
}
func ValidID(value string) bool {
	if value == "" || len(value) > 64 {
		return false
	}
	for _, c := range []byte(value) {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}
func taskID(v any) string {
	value, ok := v.(string)
	if !ok {
		return ""
	}
	value = strings.TrimSpace(value)
	if !ValidID(value) {
		return ""
	}
	return value
}
func TruncateChars(s string, max int) string {
	s = strings.TrimSpace(s)
	if max <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) > max {
		return string(r[:max])
	}
	return s
}
func ParseTimestamp(s string) *chronotime.Time {
	value, err := chronotime.ParseRFC3339(s)
	if err != nil {
		return nil
	}
	// The source turn oracle converts Chrono into SystemTime. That bridge
	// deliberately carries a leap nanosecond into the next ordinary second.
	if value.LeapSecond() {
		value, err = chronotime.FromUnix(value.Unix()+int64(value.Nanosecond()/1_000_000_000), value.Nanosecond()%1_000_000_000)
		if err != nil {
			return nil
		}
	}
	return &value
}
func FindTaskNotifications(line string) [][2]string {
	const notif = "<task-notification>"
	out := [][2]string{}
	pos := 0
	for pos < len(line) {
		relative := strings.Index(line[pos:], notif)
		if relative < 0 {
			break
		}
		start := pos + relative + len(notif)
		next := len(line)
		if rel := strings.Index(line[start:], notif); rel >= 0 {
			next = start + rel
		}
		segment := line[start:next]
		pos = next
		id, end, ok := tagValue(segment, "task-id", 0)
		if !ok || !ValidID(id) {
			continue
		}
		status, _, _ := tagValue(segment, "status", end)
		switch status {
		case "completed", "failed", "killed", "stopped":
		default:
			status = "completed"
		}
		out = append(out, [2]string{id, status})
	}
	return out
}
func tagValue(segment, tag string, from int) (string, int, bool) {
	if from >= len(segment) {
		return "", 0, false
	}
	open, close := "<"+tag+">", "</"+tag+">"
	start := strings.Index(segment[from:], open)
	if start < 0 {
		return "", 0, false
	}
	start += from + len(open)
	end := strings.Index(segment[start:], close)
	if end < 0 {
		return "", 0, false
	}
	end += start
	return segment[start:end], end + len(close), true
}

type CodexScan struct {
	LatestTurn       *string
	TurnComplete     bool
	AbortedAt        *chronotime.Time
	LastAgentMessage *string
	LastEventOrdinal uint64
}

func (s CodexScan) TailOpen() *bool {
	if s.TurnComplete || (s.LatestTurn == nil && s.AbortedAt != nil) {
		v := false
		return &v
	}
	if s.LatestTurn != nil {
		v := true
		return &v
	}
	return nil
}
func ScanCodex(rollout string, afterOrdinal uint64) CodexScan {
	var scan CodexScan
	eachLine(rollout, func(line string) { FeedCodexLine(&scan, line, &afterOrdinal) })
	return scan
}
func FeedCodexLine(scan *CodexScan, line string, afterOrdinal *uint64) {
	line = strings.TrimSpace(line)
	if line == "" {
		return
	}
	v := ParseLine(line)
	ordinal := uintValue(at(v, "ordinal"))
	if afterOrdinal != nil && ordinal <= *afterOrdinal {
		return
	}
	if text(at(v, "type")) != "event_msg" {
		return
	}
	if ordinal > scan.LastEventOrdinal {
		scan.LastEventOrdinal = ordinal
	}
	payload := at(v, "payload")
	turn, hasTurn := at(payload, "turn_id").(string)
	same := hasTurn && scan.LatestTurn != nil && turn == *scan.LatestTurn
	switch text(at(payload, "type")) {
	case "task_started":
		scan.LatestTurn = nil
		if hasTurn {
			scan.LatestTurn = &turn
		}
		scan.TurnComplete = false
		scan.AbortedAt = nil
	case "turn_aborted":
		if same {
			scan.LatestTurn = nil
			scan.AbortedAt = ParseTimestamp(text(at(v, "timestamp")))
			if scan.AbortedAt == nil {
				now := chronotime.Now()
				scan.AbortedAt = &now
			}
		}
	case "task_complete":
		if same {
			scan.TurnComplete = true
			scan.LastAgentMessage = stringValue(at(payload, "last_agent_message"))
		}
	}
}
func CodexLastOrdinal(rollout string) uint64 {
	var maximum uint64
	eachLine(rollout, func(line string) {
		if n := uintValue(at(ParseLine(line), "ordinal")); n > maximum {
			maximum = n
		}
	})
	return maximum
}
func eachLine(text string, feed func(string)) {
	if text == "" {
		return
	}
	lines := strings.Split(text, "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	for _, line := range lines {
		feed(strings.TrimSuffix(line, "\r"))
	}
}
func at(value any, key string) any { object, _ := value.(map[string]any); return object[key] }
func text(v any) string            { s, _ := v.(string); return s }
func boolean(v any) bool           { b, _ := v.(bool); return b }
func stringValue(v any) *string {
	s, ok := v.(string)
	if !ok {
		return nil
	}
	return &s
}
func nonempty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
func uintValue(v any) uint64 {
	n, ok := v.(json.Number)
	if !ok {
		return 0
	}
	value, err := strconv.ParseUint(string(n), 10, 64)
	if err != nil {
		return 0
	}
	return value
}
