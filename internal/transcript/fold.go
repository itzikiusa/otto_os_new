package transcript

import (
	"sort"
	"strconv"
)

const PageBytesBudget = 2 * 1024 * 1024

type PriceFn func(model string, input, output, cacheRead, cacheWrite uint64) float64
type FoldOpts struct {
	Images    *ImageStore
	Price     PriceFn
	Subagents []SubagentMeta
}
type FoldedTurn struct {
	Turn        Turn
	First, Last uint64
}
type Folded struct {
	Provider                     Provider
	SessionID, Title, CWD, Model *string
	Turns                        []FoldedTurn
	Stats                        Stats
	Artifacts                    []Artifact
	RecordCount                  uint64
	FirstPrompt, FirstTS, LastTS *string
}

func (f Folded) Page(before *uint64, limit int, subagents []SubagentMeta) Transcript {
	if limit < 1 {
		limit = 1
	}
	eligible := []FoldedTurn{}
	for _, t := range f.Turns {
		if before == nil || t.First < *before {
			eligible = append(eligible, t)
		}
	}
	start := len(eligible) - limit
	if start < 0 {
		start = 0
	}
	bytes, kept := 0, 0
	for i := len(eligible) - 1; i >= start; i-- {
		bytes += len(SourceJSON(eligible[i].Turn))
		if kept > 0 && bytes > PageBytesBudget {
			break
		}
		kept++
	}
	start = len(eligible) - kept
	cursor := "0"
	if kept > 0 {
		cursor = strconv.FormatUint(eligible[start].First, 10)
	} else if before != nil {
		cursor = strconv.FormatUint(*before, 10)
	}
	return f.selectedPage(eligible[start:], cursor, start > 0, subagents)
}

func (f Folded) selectedPage(selected []FoldedTurn, cursor string, earlier bool, subagents []SubagentMeta) Transcript {
	turns := make([]Turn, 0, len(selected))
	for _, item := range selected {
		turns = append(turns, cloneTurn(item.Turn))
	}
	if subagents == nil {
		subagents = []SubagentMeta{}
	}
	return Transcript{SessionID: copyPtr(f.SessionID), Provider: f.Provider, Title: copyPtr(f.Title), CWD: copyPtr(f.CWD), Model: copyPtr(f.Model), Cursor: cursor, HasEarlier: earlier, Turns: turns, Stats: cloneStats(f.Stats), Subagents: cloneSubagents(subagents)}
}
func (f Folded) TurnsSince(since uint64) []Turn {
	out := []Turn{}
	for _, t := range f.Turns {
		if t.Last >= since {
			out = append(out, cloneTurn(t.Turn))
		}
	}
	return out
}

type blockRef struct{ turn, block int }
type foldState struct {
	provider                                                   Provider
	opts                                                       FoldOpts
	turns                                                      []FoldedTurn
	stats                                                      Stats
	sessionID, title, cwd, model, firstPrompt, firstTS, lastTS *string
	toolCalls                                                  map[string]blockRef
	agentIDs                                                   map[string]string
	pendingNotes                                               []SystemNote
	pendingBlocks                                              []Block
	artifacts                                                  []Artifact
	artifactIndex                                              map[string]int
	inputTokens, outputTokens, cacheRead, cacheWrite           uint64
	usageSeen                                                  bool
	costUSD                                                    float64
	costFallback                                               *float64
	pendingUsage                                               *TurnUsage
}

func newFold(provider Provider, opts FoldOpts) *foldState {
	opts.Subagents = cloneSubagents(opts.Subagents)
	return &foldState{provider: provider, opts: opts, turns: []FoldedTurn{}, toolCalls: map[string]blockRef{}, agentIDs: map[string]string{}, pendingNotes: []SystemNote{}, pendingBlocks: []Block{}, artifacts: []Artifact{}, artifactIndex: map[string]int{}}
}
func (f *foldState) sawTS(ts *string) {
	if ts != nil {
		if f.firstTS == nil {
			f.firstTS = copyPtr(ts)
		}
		f.lastTS = copyPtr(ts)
	}
}
func (f *foldState) newTurn(id string, role Role, ts, model *string, index uint64) int {
	turn := Turn{ID: id, Role: role, TS: copyPtr(ts), Blocks: f.pendingBlocks, Model: copyPtr(model), System: f.pendingNotes}
	f.pendingBlocks = []Block{}
	f.pendingNotes = []SystemNote{}
	if role == RoleAssistant {
		turn.Usage = f.pendingUsage
		f.pendingUsage = nil
	}
	f.turns = append(f.turns, FoldedTurn{Turn: turn, First: index, Last: index})
	f.stats.Turns++
	return len(f.turns) - 1
}
func (f *foldState) touch(turn int, index uint64) {
	if turn >= 0 && turn < len(f.turns) && f.turns[turn].Last < index {
		f.turns[turn].Last = index
	}
}
func (f *foldState) lastTurn() *int {
	if len(f.turns) == 0 {
		return nil
	}
	n := len(f.turns) - 1
	return &n
}
func (f *foldState) lastTurnWithRole(role Role) *int {
	for i := len(f.turns) - 1; i >= 0; i-- {
		if f.turns[i].Turn.Role == role {
			return &i
		}
	}
	return nil
}
func capBlock(b Block) Block {
	switch b.Kind {
	case "text":
		b.MD, _ = CapText(b.MD)
	case "queued":
		b.Text, _ = CapText(b.Text)
	case "tool_call":
		b.Input = ClipInput(b.Input)
		if b.Result != nil {
			b.Result.Cap()
		}
	}
	return b
}
func (f *foldState) pushBlock(turn int, b Block, index uint64) int {
	b = capBlock(b)
	f.turns[turn].Turn.Blocks = append(f.turns[turn].Turn.Blocks, b)
	f.touch(turn, index)
	if b.Kind == "tool_call" {
		f.stats.ToolCalls++
	}
	return len(f.turns[turn].Turn.Blocks) - 1
}
func (f *foldState) pushToolCall(turn int, id, name string, kind ToolKind, title string, input any, result *ToolResult, index uint64) blockRef {
	b := f.pushBlock(turn, Block{Kind: "tool_call", ID: id, Name: name, Tool: kind, Title: title, Input: cloneAny(input), Result: cloneResult(result)}, index)
	ref := blockRef{turn, b}
	if id != "" {
		f.toolCalls[id] = ref
	}
	return ref
}
func (f *foldState) attachResult(id string, result ToolResult, index uint64) *blockRef {
	ref, ok := f.toolCalls[id]
	if !ok {
		return nil
	}
	block := &f.turns[ref.turn].Turn.Blocks[ref.block]
	if block.Kind == "tool_call" {
		result.Cap()
		if prev := block.Result; prev != nil {
			if result.Patch == nil {
				result.Patch = copyPtr(prev.Patch)
			}
			if result.FilePath == nil {
				result.FilePath = copyPtr(prev.FilePath)
			}
			if result.Text == nil {
				result.Text = copyPtr(prev.Text)
				result.Bytes = prev.Bytes
				result.Truncated = prev.Truncated
			}
		}
		block.Result = cloneResult(&result)
	}
	f.touch(ref.turn, index)
	return &ref
}
func (f *foldState) resultMut(ref blockRef) *ToolResult {
	if ref.turn < 0 || ref.turn >= len(f.turns) || ref.block < 0 || ref.block >= len(f.turns[ref.turn].Turn.Blocks) {
		return nil
	}
	b := &f.turns[ref.turn].Turn.Blocks[ref.block]
	if b.Kind == "tool_call" {
		return b.Result
	}
	return nil
}
func (f *foldState) callInput(ref blockRef) any {
	if ref.turn < 0 || ref.turn >= len(f.turns) || ref.block < 0 || ref.block >= len(f.turns[ref.turn].Turn.Blocks) {
		return nil
	}
	b := f.turns[ref.turn].Turn.Blocks[ref.block]
	if b.Kind == "tool_call" {
		return b.Input
	}
	return nil
}
func (f *foldState) note(turn *int, note SystemNote, index uint64) {
	if turn != nil && *turn >= 0 && *turn < len(f.turns) {
		f.turns[*turn].Turn.System = append(f.turns[*turn].Turn.System, note)
		f.touch(*turn, index)
	} else {
		f.pendingNotes = append(f.pendingNotes, note)
	}
}
func (f *foldState) blockOrPending(turn *int, b Block, index uint64) {
	if turn != nil && *turn >= 0 && *turn < len(f.turns) {
		f.pushBlock(*turn, b, index)
	} else {
		f.pendingBlocks = append(f.pendingBlocks, b)
	}
}
func (f *foldState) unknown(label string, index uint64) {
	f.stats.UnknownRecords++
	f.blockOrPending(f.lastTurn(), Block{Kind: "notice", Note: SystemNote{Kind: NoteOther, Title: "Unknown record: " + label}}, index)
}
func (f *foldState) thinking(turn int, index uint64) {
	f.stats.ThinkingSteps++
	f.touch(turn, index)
	blocks := f.turns[turn].Turn.Blocks
	for i := len(blocks) - 1; i >= 0; i-- {
		if blocks[i].Kind == "thinking" {
			blocks[i].Count++
			return
		}
	}
	f.turns[turn].Turn.Blocks = append(blocks, Block{Kind: "thinking", Count: 1})
}
func (f *foldState) image(mediaType, data string) string {
	if f.opts.Images != nil {
		return f.opts.Images.Put(mediaType, data)
	}
	return ImageID(data)
}
func resultFromText(ok bool, text string, imageIDs []string) ToolResult {
	capped, truncated := CapText(text)
	if imageIDs == nil {
		imageIDs = []string{}
	}
	return ToolResult{OK: ok, Text: nonempty(capped), Truncated: truncated, Bytes: uint64(len(text)), ImageIDs: imageIDs}
}
func (f *foldState) artifact(kind ArtifactKind, path, url *string, turnID string, producedAt *string) *Artifact {
	key := path
	if key == nil {
		key = url
	}
	if key == nil {
		return nil
	}
	id := ArtifactID(kind, *key)
	label := *key
	if path != nil {
		label = Basename(*path)
	} else if url != nil && kind == ArtifactPR {
		label = PRLabel(*url)
	}
	var mime *string
	if path != nil {
		mime = MIMEForPath(*path)
	}
	art := Artifact{ID: id, Kind: kind, Label: label, Path: copyPtr(path), URL: copyPtr(url), MIME: mime, ProducedAt: copyPtr(producedAt), TurnID: turnID}
	if index, ok := f.artifactIndex[id]; ok {
		f.artifacts[index].TurnID = turnID
		if producedAt != nil {
			f.artifacts[index].ProducedAt = copyPtr(producedAt)
		}
	} else {
		f.artifactIndex[id] = len(f.artifacts)
		f.artifacts = append(f.artifacts, art)
	}
	return &art
}
func (f *foldState) usage(model string, input, output, cacheRead, cacheWrite uint64) {
	f.usageSeen = true
	f.inputTokens = satAdd(f.inputTokens, input)
	f.outputTokens = satAdd(f.outputTokens, output)
	f.cacheRead = satAdd(f.cacheRead, cacheRead)
	f.cacheWrite = satAdd(f.cacheWrite, cacheWrite)
	if f.opts.Price != nil {
		f.costUSD += f.opts.Price(model, input, output, cacheRead, cacheWrite)
	}
}
func (f *foldState) turnUsage(turn *int, u TurnUsage, index uint64) {
	if turn != nil && *turn >= 0 && *turn < len(f.turns) {
		t := &f.turns[*turn].Turn
		if t.Usage == nil {
			t.Usage = &TurnUsage{}
		}
		t.Usage.Add(u)
		f.touch(*turn, index)
	} else {
		if f.pendingUsage == nil {
			f.pendingUsage = &TurnUsage{}
		}
		f.pendingUsage.Add(u)
	}
}
func (f *foldState) addDuration(ms uint64) {
	total := ms
	if f.stats.DurationMS != nil {
		total = satAdd(*f.stats.DurationMS, ms)
	}
	f.stats.DurationMS = &total
}
func (f *foldState) toolBlock(id string) *Block {
	ref, ok := f.toolCalls[id]
	if !ok {
		return nil
	}
	b := cloneBlock(f.turns[ref.turn].Turn.Blocks[ref.block])
	return &b
}
func (f *foldState) subagentStatus(ref blockRef) *SubagentStatus {
	b := f.turns[ref.turn].Turn.Blocks[ref.block]
	if b.Kind != "tool_call" {
		return nil
	}
	v := SubagentRunning
	if b.Result != nil {
		v = SubagentError
		if b.Result.OK {
			v = SubagentDone
		}
	}
	return &v
}

type placement struct {
	ref   blockRef
	block Block
}

func (f *foldState) subagentPlacements(keep func(int) bool) []placement {
	out := []placement{}
	covered := map[string]bool{}
	for _, meta := range f.opts.Subagents {
		if meta.ToolUseID == nil {
			continue
		}
		ref, ok := f.toolCalls[*meta.ToolUseID]
		if !ok {
			continue
		}
		covered[*meta.ToolUseID] = true
		if !keep(ref.turn) {
			continue
		}
		out = append(out, placement{ref, Block{Kind: "subagent", AgentID: meta.AgentID, Description: meta.Description, AgentType: meta.AgentType, Status: f.subagentStatus(ref)}})
	}
	for id, agentID := range f.agentIDs {
		if covered[id] {
			continue
		}
		ref, ok := f.toolCalls[id]
		if !ok || !keep(ref.turn) {
			continue
		}
		input := f.callInput(ref)
		agentType := "agent"
		if v, ok := at(input, "subagent_type").(string); ok {
			agentType = v
		}
		out = append(out, placement{ref, Block{Kind: "subagent", AgentID: agentID, Description: text(at(input, "description")), AgentType: agentType, Status: f.subagentStatus(ref)}})
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i].ref, out[j].ref
		return a.turn > b.turn || a.turn == b.turn && a.block > b.block
	})
	return out
}
func insertBlock(turn *Turn, ref blockRef, b Block) {
	at := ref.block + 1
	if at > len(turn.Blocks) {
		at = len(turn.Blocks)
	}
	turn.Blocks = append(turn.Blocks, Block{})
	copy(turn.Blocks[at+1:], turn.Blocks[at:])
	turn.Blocks[at] = b
}
func (f *foldState) metadata(count uint64) Folded {
	stats := cloneStats(f.stats)
	if f.usageSeen {
		input := satAdd(satAdd(f.inputTokens, f.cacheRead), f.cacheWrite)
		output := f.outputTokens
		stats.InputTokens = &input
		stats.OutputTokens = &output
	}
	stats.CostUSD = copyPtr(f.costFallback)
	if f.usageSeen && f.opts.Price != nil {
		cost := f.costUSD
		stats.CostUSD = &cost
	}
	return Folded{Provider: f.provider, SessionID: copyPtr(f.sessionID), Title: copyPtr(f.title), CWD: copyPtr(f.cwd), Model: copyPtr(f.model), Stats: stats, Turns: []FoldedTurn{}, Artifacts: []Artifact{}, RecordCount: count, FirstPrompt: copyPtr(f.firstPrompt), FirstTS: copyPtr(f.firstTS), LastTS: copyPtr(f.lastTS)}
}
func (f *foldState) snapshot(count uint64) Folded {
	out := f.metadata(count)
	for _, item := range f.turns {
		out.Turns = append(out.Turns, FoldedTurn{Turn: cloneTurn(item.Turn), First: item.First, Last: item.Last})
	}
	for _, art := range f.artifacts {
		out.Artifacts = append(out.Artifacts, cloneArtifact(art))
	}
	if len(out.Turns) > 0 {
		last := &out.Turns[len(out.Turns)-1].Turn
		last.System = append(last.System, cloneNotes(f.pendingNotes)...)
		for _, b := range f.pendingBlocks {
			last.Blocks = append(last.Blocks, capBlock(cloneBlock(b)))
		}
	} else if len(f.pendingNotes) > 0 || len(f.pendingBlocks) > 0 {
		turn := Turn{ID: "r0", Role: RoleUser, TS: copyPtr(f.firstTS), Blocks: []Block{}, System: cloneNotes(f.pendingNotes)}
		for _, b := range f.pendingBlocks {
			turn.Blocks = append(turn.Blocks, cloneBlock(b))
		}
		out.Turns = append(out.Turns, FoldedTurn{Turn: turn})
		out.Stats.Turns++
	}
	for _, p := range f.subagentPlacements(func(int) bool { return true }) {
		insertBlock(&out.Turns[p.ref.turn].Turn, p.ref, p.block)
	}
	return out
}
func (f *foldState) window(count uint64, before *uint64, limit, byteLimit int) Folded {
	if len(f.turns) == 0 {
		return f.snapshot(count)
	}
	if limit < 1 {
		limit = 1
	}
	out := f.metadata(count)
	end := sort.Search(len(f.turns), func(i int) bool { return before != nil && f.turns[i].First >= *before })
	start := end - limit
	if start < 0 {
		start = 0
	}
	bytes := 0
	for index := end - 1; index >= start; index-- {
		item := f.turns[index]
		item.Turn = cloneTurn(item.Turn)
		if index == len(f.turns)-1 {
			item.Turn.System = append(item.Turn.System, cloneNotes(f.pendingNotes)...)
			for _, b := range f.pendingBlocks {
				item.Turn.Blocks = append(item.Turn.Blocks, capBlock(cloneBlock(b)))
			}
		}
		for _, p := range f.subagentPlacements(func(turn int) bool { return turn == index }) {
			insertBlock(&item.Turn, p.ref, p.block)
		}
		bytes += len(SourceJSON(item.Turn))
		if len(out.Turns) > 0 && bytes > byteLimit {
			break
		}
		out.Turns = append(out.Turns, item)
	}
	for i, j := 0, len(out.Turns)-1; i < j; i, j = i+1, j-1 {
		out.Turns[i], out.Turns[j] = out.Turns[j], out.Turns[i]
	}
	return out
}
func (f *foldState) page(count uint64, before *uint64, limit int, subagents []SubagentMeta) Transcript {
	window := f.window(count, before, limit, PageBytesBudget)
	page := window.Page(before, limit, subagents)
	if len(window.Turns) > 0 {
		page.HasEarlier = len(f.turns) > 0 && f.turns[0].First < window.Turns[0].First
	}
	return page
}
func (f *foldState) turnsSince(since uint64) []Turn {
	if len(f.turns) == 0 {
		return f.snapshot(0).TurnsSince(since)
	}
	out := []Turn{}
	indices := map[int]int{}
	for index, item := range f.turns {
		if item.Last >= since {
			indices[index] = len(out)
			out = append(out, cloneTurn(item.Turn))
		}
	}
	if len(out) == 0 {
		return out
	}
	if index, ok := indices[len(f.turns)-1]; ok {
		out[index].System = append(out[index].System, cloneNotes(f.pendingNotes)...)
		for _, b := range f.pendingBlocks {
			out[index].Blocks = append(out[index].Blocks, capBlock(cloneBlock(b)))
		}
	}
	for _, p := range f.subagentPlacements(func(turn int) bool { _, ok := indices[turn]; return ok }) {
		insertBlock(&out[indices[p.ref.turn]], p.ref, p.block)
	}
	return out
}

// finish transfers the completed fold to its caller. Whole-file consumers do
// not need a live builder, so they avoid cloning all retained turns/artifacts.
func (f *foldState) finish(count uint64) Folded {
	if last := f.lastTurn(); last != nil {
		notes, blocks := f.pendingNotes, f.pendingBlocks
		f.pendingNotes = []SystemNote{}
		f.pendingBlocks = []Block{}
		index := f.turns[*last].Last
		for _, note := range notes {
			f.note(last, note, index)
		}
		for _, block := range blocks {
			f.pushBlock(*last, block, index)
		}
	} else if len(f.pendingNotes) > 0 || len(f.pendingBlocks) > 0 {
		f.newTurn("r0", RoleUser, f.firstTS, nil, 0)
	}
	for _, p := range f.subagentPlacements(func(int) bool { return true }) {
		insertBlock(&f.turns[p.ref.turn].Turn, p.ref, p.block)
	}
	out := f.metadata(count)
	out.Turns = f.turns
	out.Artifacts = f.artifacts
	return out
}
