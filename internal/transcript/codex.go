package transcript

import (
	"fmt"
	"strings"
)

type codexTokenSnapshot struct {
	model                 string
	input, output, cached uint64
}
type codexTotals struct{ input, cached, cacheWrite, output, reasoning uint64 }

func readCodexTotals(v any) *codexTotals {
	if _, ok := v.(map[string]any); !ok {
		return nil
	}
	return &codexTotals{input: u64Default(v, "input_tokens"), cached: u64Default(v, "cached_input_tokens"), cacheWrite: u64Default(v, "cache_write_input_tokens"), output: u64Default(v, "output_tokens"), reasoning: u64Default(v, "reasoning_output_tokens")}
}
func (t codexTotals) since(prev codexTotals) *codexTotals {
	if t.input < prev.input || t.cached < prev.cached || t.cacheWrite < prev.cacheWrite || t.output < prev.output || t.reasoning < prev.reasoning {
		return nil
	}
	return &codexTotals{input: t.input - prev.input, cached: t.cached - prev.cached, cacheWrite: t.cacheWrite - prev.cacheWrite, output: t.output - prev.output, reasoning: t.reasoning - prev.reasoning}
}
func (t codexTotals) usage() TurnUsage {
	return TurnUsage{InputTokens: satSub(t.input, t.cached), OutputTokens: t.output, ThinkingTokens: t.reasoning, CacheReadTokens: t.cached, CacheCreationTokens: t.cacheWrite}
}
func satSub(a, b uint64) uint64 {
	if a < b {
		return 0
	}
	return a - b
}

type CodexFolder struct {
	f                                     *foldState
	count                                 uint64
	newEra, hasAgentEvents, hasUserEvents bool
	turnsByID                             map[string]int
	curAssistant                          *int
	lastTokens                            *codexTokenSnapshot
	pendingPatchCalls                     []blockRef
	cliVersion                            *string
	prevTotals                            *codexTotals
}

func NewCodexFolder(opts FoldOpts) *CodexFolder {
	return &CodexFolder{f: newFold(ProviderCodex, opts), turnsByID: map[string]int{}, pendingPatchCalls: []blockRef{}}
}
func FoldCodex(records []any, opts FoldOpts) Folded {
	f := NewCodexFolder(opts)
	for _, v := range records {
		f.Prescan(v)
	}
	for _, v := range records {
		f.Push(v)
	}
	return f.intoFolded()
}
func (c *CodexFolder) flip(v any) bool {
	if text(at(v, "type")) != "event_msg" {
		return false
	}
	var flag *bool
	switch text(at(at(v, "payload"), "type")) {
	case "item_completed":
		flag = &c.newEra
	case "agent_message":
		flag = &c.hasAgentEvents
	case "user_message":
		flag = &c.hasUserEvents
	default:
		return false
	}
	flipped := !*flag
	*flag = true
	return flipped
}
func (c *CodexFolder) Prescan(v any) { c.flip(v) }
func (c *CodexFolder) Push(v any) bool {
	refold := c.flip(v) && c.count > 0
	c.record(c.count, v)
	c.count++
	return refold
}
func (c *CodexFolder) RecordCount() uint64               { return c.count }
func (c *CodexFolder) SetSubagents(metas []SubagentMeta) { c.f.opts.Subagents = cloneSubagents(metas) }
func (c *CodexFolder) applyPendingTokens(stats *Stats) {
	if t := c.lastTokens; t != nil {
		input, output := t.input, t.output
		if stats.InputTokens != nil {
			input = satAdd(*stats.InputTokens, input)
		}
		if stats.OutputTokens != nil {
			output = satAdd(*stats.OutputTokens, output)
		}
		stats.InputTokens = &input
		stats.OutputTokens = &output
		if c.f.opts.Price != nil {
			cost := c.f.costUSD + c.f.opts.Price(t.model, satSub(t.input, t.cached), t.output, t.cached, 0)
			stats.CostUSD = &cost
		}
	}
}
func (c *CodexFolder) BoundedSnapshot(limit, byteLimit int) Folded {
	out := c.f.window(c.count, nil, limit, byteLimit)
	c.applyPendingTokens(&out.Stats)
	return out
}
func (c *CodexFolder) Page(before *uint64, limit int, subagents []SubagentMeta) Transcript {
	out := c.f.page(c.count, before, limit, subagents)
	c.applyPendingTokens(&out.Stats)
	return out
}
func (c *CodexFolder) Snapshot() Folded {
	out := c.f.snapshot(c.count)
	if t := c.lastTokens; t != nil {
		input := satAdd(satAdd(c.f.inputTokens, satSub(t.input, t.cached)), satAdd(c.f.cacheRead, t.cached))
		input = satAdd(input, c.f.cacheWrite)
		output := satAdd(c.f.outputTokens, t.output)
		out.Stats.InputTokens = &input
		out.Stats.OutputTokens = &output
		if c.f.opts.Price != nil {
			cost := c.f.costUSD + c.f.opts.Price(t.model, satSub(t.input, t.cached), t.output, t.cached, 0)
			out.Stats.CostUSD = &cost
		}
	}
	return out
}
func (c *CodexFolder) TurnsSince(since uint64) []Turn { return c.f.turnsSince(since) }
func (c *CodexFolder) ToolBlock(id string) *Block     { return c.f.toolBlock(id) }
func (c *CodexFolder) Artifacts() []Artifact {
	out := []Artifact{}
	for _, a := range c.f.artifacts {
		out = append(out, cloneArtifact(a))
	}
	return out
}
func (c *CodexFolder) record(index uint64, v any) {
	f := c.f
	f.sawTS(stringValue(at(v, "timestamp")))
	p := at(v, "payload")
	kind, typed := at(v, "type").(string)
	switch kind {
	case "session_meta":
		f.sessionID = firstString(p, "session_id", "id")
		if f.sessionID == nil {
			f.sessionID = stringValue(at(v, "id"))
		}
		if f.cwd == nil {
			f.cwd = stringValue(at(p, "cwd"))
		}
		if m := ModelName(at(p, "model")); m != nil {
			f.model = m
		}
		c.cliVersion = stringValue(at(p, "cli_version"))
	case "turn_context":
		if f.cwd == nil {
			f.cwd = stringValue(at(p, "cwd"))
		}
		if m := ModelName(at(p, "model")); m != nil {
			f.model = m
		}
	case "world_state":
	case "compacted":
		f.note(f.lastTurn(), SystemNote{Kind: NoteCompaction, Title: "Context compacted"}, index)
	case "token_usage_record":
		c.tokens(firstPresent(p, "thread_token_usage", "usage"))
	case "event_msg":
		c.event(index, v, p)
	case "response_item":
		c.responseItem(index, v, p)
	case UnparseableType:
		f.unknown("unparseable line", index)
	default:
		if !typed {
			kind = "(untyped)"
		}
		f.unknown(kind, index)
	}
}
func (c *CodexFolder) tokens(total any) {
	if _, ok := total.(map[string]any); !ok {
		return
	}
	model := "codex"
	if c.f.model != nil {
		model = *c.f.model
	}
	c.lastTokens = &codexTokenSnapshot{model: model, input: u64Default(total, "input_tokens"), output: u64Default(total, "output_tokens"), cached: u64Default(total, "cached_input_tokens")}
}
func (c *CodexFolder) turnTokens(index uint64, total, last any) {
	cur := readCodexTotals(total)
	if cur == nil {
		return
	}
	var call *codexTotals
	if c.prevTotals != nil {
		call = cur.since(*c.prevTotals)
	}
	if call == nil {
		call = readCodexTotals(last)
		if call == nil {
			call = cur
		}
	}
	c.prevTotals = cur
	if *call == (codexTotals{}) {
		return
	}
	turn := c.f.lastTurn()
	if turn != nil && c.f.turns[*turn].Turn.Role != RoleAssistant {
		turn = nil
	}
	c.f.turnUsage(turn, call.usage(), index)
}
func (c *CodexFolder) turnFor(id string, role Role, ts *string, index uint64) int {
	suffix := ":a"
	if role == RoleUser {
		suffix = ":u"
	}
	key := id + suffix
	if turn, ok := c.turnsByID[key]; ok {
		c.f.touch(turn, index)
		return turn
	}
	var model *string
	if role == RoleAssistant {
		model = c.f.model
	}
	turn := c.f.newTurn(key, role, ts, model, index)
	c.turnsByID[key] = turn
	return turn
}
func (c *CodexFolder) assistantTurn(ts *string, index uint64) int {
	if c.curAssistant != nil {
		c.f.touch(*c.curAssistant, index)
		return *c.curAssistant
	}
	turn := c.f.newTurn(fmt.Sprintf("r%d", index), RoleAssistant, ts, c.f.model, index)
	c.curAssistant = &turn
	return turn
}
func (c *CodexFolder) assistantTurnAny(ts *string, index uint64) int {
	if !c.newEra {
		return c.assistantTurn(ts, index)
	}
	if turn := c.f.lastTurnWithRole(RoleAssistant); turn != nil {
		c.f.touch(*turn, index)
		return *turn
	}
	return c.f.newTurn(fmt.Sprintf("r%d", index), RoleAssistant, ts, c.f.model, index)
}
func (c *CodexFolder) userTurnOld(text string, ts *string, index uint64) {
	turn := c.f.newTurn(fmt.Sprintf("r%d", index), RoleUser, ts, nil, index)
	c.curAssistant = nil
	if c.f.firstPrompt == nil {
		prompt := Clip(text, 300)
		c.f.firstPrompt = &prompt
	}
	c.f.pushBlock(turn, Block{Kind: "text", MD: text}, index)
}
func (c *CodexFolder) textBlock(turn int, body string, ts *string, index uint64) {
	if strings.TrimSpace(body) == "" {
		return
	}
	c.f.pushBlock(turn, Block{Kind: "text", MD: body}, index)
	for _, url := range PRURLs(body) {
		c.f.artifact(ArtifactPR, nil, &url, c.f.turns[turn].Turn.ID, ts)
	}
}
func firstPresent(v any, keys ...string) any {
	obj, _ := v.(map[string]any)
	for _, key := range keys {
		if value, ok := obj[key]; ok {
			return value
		}
	}
	return nil
}

func (c *CodexFolder) intoFolded() Folded {
	if t := c.lastTokens; t != nil {
		c.f.usage(t.model, satSub(t.input, t.cached), t.output, t.cached, 0)
		c.lastTokens = nil
	}
	return c.f.finish(c.count)
}
