package transcript

import (
	"fmt"
	"strconv"
	"strings"
)

type taskCreate struct {
	ref     blockRef
	subject string
}
type ClaudeFolder struct {
	f            *foldState
	count        uint64
	requestTurns map[string]int
	usageSeen    map[string]bool
	tasks        []TaskItem
	taskCreates  map[string]taskCreate
}

func NewClaudeFolder(opts FoldOpts) *ClaudeFolder {
	return &ClaudeFolder{f: newFold(ProviderClaude, opts), requestTurns: map[string]int{}, usageSeen: map[string]bool{}, tasks: []TaskItem{}, taskCreates: map[string]taskCreate{}}
}
func FoldClaude(records []any, opts FoldOpts) Folded {
	f := NewClaudeFolder(opts)
	for _, v := range records {
		f.Push(v)
	}
	return f.intoFolded()
}
func (c *ClaudeFolder) Push(v any)                        { c.record(c.count, v); c.count++ }
func (c *ClaudeFolder) RecordCount() uint64               { return c.count }
func (c *ClaudeFolder) SetSubagents(metas []SubagentMeta) { c.f.opts.Subagents = cloneSubagents(metas) }
func (c *ClaudeFolder) BoundedSnapshot(limit, byteLimit int) Folded {
	return c.f.window(c.count, nil, limit, byteLimit)
}
func (c *ClaudeFolder) Page(before *uint64, limit int, metas []SubagentMeta) Transcript {
	return c.f.page(c.count, before, limit, metas)
}
func (c *ClaudeFolder) Snapshot() Folded               { return c.f.snapshot(c.count) }
func (c *ClaudeFolder) TurnsSince(since uint64) []Turn { return c.f.turnsSince(since) }
func (c *ClaudeFolder) ToolBlock(id string) *Block     { return c.f.toolBlock(id) }
func (c *ClaudeFolder) Artifacts() []Artifact {
	out := []Artifact{}
	for _, a := range c.f.artifacts {
		out = append(out, cloneArtifact(a))
	}
	return out
}
func (c *ClaudeFolder) record(index uint64, v any) {
	f := c.f
	if f.sessionID == nil {
		f.sessionID = firstString(v, "sessionId", "session_id")
	}
	if f.cwd == nil {
		f.cwd = stringValue(at(v, "cwd"))
	}
	f.sawTS(stringValue(at(v, "timestamp")))
	kind, typed := at(v, "type").(string)
	switch kind {
	case "user":
		c.user(index, v)
	case "assistant":
		c.assistant(index, v)
	case "system":
		c.system(index, v)
	case "attachment":
		a := at(v, "attachment")
		body := firstString(a, "content", "text", "message", "filename", "path")
		if body != nil {
			value := Clip(*body, 500)
			body = &value
		}
		f.note(f.lastTurn(), SystemNote{Kind: NoteAttachment, Title: strings.ReplaceAll(stringOr(at(a, "type"), "attachment"), "_", " "), Body: body}, index)
	case "queue-operation":
		op := QueueEnqueue
		if p := ParseQueueOp(text(at(v, "operation"))); p != nil {
			op = *p
		}
		content := text(at(v, "content"))
		trim := strings.TrimLeftFunc(content, func(r rune) bool { return strings.TrimSpace(string(r)) == "" })
		injected := strings.HasPrefix(trim, "<task-notification>") || strings.HasPrefix(trim, "<system-reminder>") || strings.HasPrefix(trim, "<system")
		f.blockOrPending(f.lastTurn(), Block{Kind: "queued", Op: op, Text: content, Injected: injected}, index)
	case "ai-title":
		if title, ok := at(v, "aiTitle").(string); ok && strings.TrimSpace(title) != "" {
			f.title = &title
		}
	case "pr-link":
		url := stringValue(at(v, "prUrl"))
		if url == nil {
			return
		}
		turn := f.lastTurn()
		id := ""
		if turn != nil {
			id = f.turns[*turn].Turn.ID
		}
		art := f.artifact(ArtifactPR, nil, url, id, stringValue(at(v, "timestamp")))
		if art != nil {
			repo := stringValue(at(v, "prRepository"))
			n := U64Of(v, "prNumber")
			if repo != nil && n != nil {
				art.Label = fmt.Sprintf("%s#%d", *repo, *n)
			}
			f.blockOrPending(turn, Block{Kind: "artifact", Artifact: *art}, index)
		}
	case "cost-state":
		if value := floatValue(at(v, "totalCostUSD")); value != nil {
			f.costFallback = value
		}
	case "last-prompt", "mode", "permission-mode", "atis-latch", "bridge-session", "file-history-snapshot", "file-history-delta":
	case UnparseableType:
		f.unknown("unparseable line", index)
	default:
		if !typed {
			kind = "(untyped)"
		}
		f.unknown(kind, index)
	}
}
func (c *ClaudeFolder) user(index uint64, v any) {
	f := c.f
	msg := at(v, "message")
	ts := stringValue(at(v, "timestamp"))
	uuid := stringOr(at(v, "uuid"), fmt.Sprintf("r%d", index))
	tur := at(v, "toolUseResult")
	prose := ""
	images := [][2]string{}
	var touched *int
	switch content := at(msg, "content").(type) {
	case string:
		prose = content
	case []any:
		for _, b := range content {
			switch text(at(b, "type")) {
			case "text":
				if value, ok := at(b, "text").(string); ok {
					if prose != "" {
						prose += "\n\n"
					}
					prose += value
				}
			case "image":
				src := at(b, "source")
				media := stringOr(at(src, "media_type"), "image/png")
				if data, ok := at(src, "data").(string); ok {
					images = append(images, [2]string{f.image(media, data), media})
				}
			case "tool_result":
				if t := c.toolResult(index, b, tur); t != nil {
					touched = t
				}
			default:
				f.note(f.lastTurn(), SystemNote{Kind: NoteOther, Title: "user block: " + stringOr(at(b, "type"), "?")}, index)
			}
		}
	}
	clean, notes := ExtractPseudoTags(prose)
	if clean != "" || len(images) > 0 {
		t := f.newTurn(uuid, RoleUser, ts, nil, index)
		if clean != "" {
			if f.firstPrompt == nil {
				value := Clip(clean, 300)
				f.firstPrompt = &value
			}
			f.pushBlock(t, Block{Kind: "text", MD: clean}, index)
		}
		for n, image := range images {
			alt := fmt.Sprintf("Image #%d", n+1)
			f.pushBlock(t, Block{Kind: "image", ID: image[0], MediaType: image[1], Alt: &alt}, index)
			path := "img:" + image[0]
			if f.opts.Images != nil {
				path = JoinPath(f.opts.Images.Dir(), image[0]+".png")
			}
			f.artifact(ArtifactImage, &path, nil, f.turns[t].Turn.ID, f.turns[t].Turn.TS)
		}
		for _, note := range notes {
			f.note(&t, note, index)
		}
	} else {
		target := touched
		if target == nil {
			target = f.lastTurn()
		}
		for _, note := range notes {
			f.note(target, note, index)
		}
	}
}
func (c *ClaudeFolder) toolResult(index uint64, b, tur any) *int {
	f := c.f
	toolID := text(at(b, "tool_use_id"))
	body := ""
	imageIDs := []string{}
	switch content := at(b, "content").(type) {
	case string:
		body = content
	case []any:
		for _, p := range content {
			switch text(at(p, "type")) {
			case "text", "tool_reference":
				key := "text"
				if text(at(p, "type")) == "tool_reference" {
					key = "tool_name"
				}
				if value, ok := at(p, key).(string); ok {
					if body != "" {
						body += "\n"
					}
					body += value
				}
			case "image":
				src := at(p, "source")
				media := stringOr(at(src, "media_type"), "image/png")
				if data, ok := at(src, "data").(string); ok {
					imageIDs = append(imageIDs, f.image(media, data))
				}
			}
		}
	}
	result := resultFromText(!boolean(at(b, "is_error")), body, imageIDs)
	if _, ok := tur.(map[string]any); ok {
		if result.Text == nil {
			out := text(at(tur, "stdout"))
			if stderr, ok := at(tur, "stderr").(string); ok && strings.TrimSpace(stderr) != "" {
				if out != "" {
					out += "\n"
				}
				out += stderr
			}
			if out != "" {
				r := resultFromText(result.OK, out, nil)
				result.Text = r.Text
				result.Truncated = r.Truncated
				result.Bytes = r.Bytes
			}
		}
		file := firstString(tur, "filePath")
		if file == nil {
			file = stringValue(at(at(tur, "file"), "filePath"))
		}
		if file != nil {
			result.Patch = StructuredPatchToUnified(at(tur, "structuredPatch"), file)
		}
		result.FilePath = file
		if agent, ok := at(tur, "agentId").(string); ok {
			f.agentIDs[toolID] = agent
		}
		if taskID, ok := at(at(tur, "task"), "id").(string); ok {
			if created, ok := c.taskCreates[toolID]; ok {
				delete(c.taskCreates, toolID)
				for i := range c.tasks {
					if c.tasks[i].ExtID == nil && c.tasks[i].Title == created.subject {
						c.tasks[i].ExtID = copyPtr(&taskID)
					}
				}
				if created.ref.turn < len(f.turns) && created.ref.block < len(f.turns[created.ref.turn].Turn.Blocks) {
					block := &f.turns[created.ref.turn].Turn.Blocks[created.ref.block]
					if block.Kind == "tasks" {
						for i := range block.Tasks {
							if block.Tasks[i].ExtID == nil && block.Tasks[i].Title == created.subject {
								block.Tasks[i].ExtID = copyPtr(&taskID)
							}
						}
					}
				}
			}
		}
	}
	if ref := f.attachResult(toolID, result, index); ref != nil {
		t := ref.turn
		return &t
	}
	preview := Clip(body, 300)
	f.note(f.lastTurn(), SystemNote{Kind: NoteOther, Title: "Orphan tool result", Body: &preview}, index)
	return nil
}
func (c *ClaudeFolder) assistant(index uint64, v any) {
	f := c.f
	msg := at(v, "message")
	rid := stringValue(at(v, "requestId"))
	model := stringValue(at(msg, "model"))
	if model != nil {
		f.model = copyPtr(model)
	}
	ts := stringValue(at(v, "timestamp"))
	turn := -1
	if rid != nil {
		if t, ok := c.requestTurns[*rid]; ok {
			turn = t
			f.touch(t, index)
		}
	}
	if turn < 0 {
		id := stringOr(at(v, "uuid"), fmt.Sprintf("r%d", index))
		if rid != nil {
			id = *rid
		}
		turn = f.newTurn(id, RoleAssistant, ts, model, index)
		if rid != nil {
			c.requestTurns[*rid] = turn
		}
	}
	if usage, ok := at(msg, "usage").(map[string]any); ok {
		key := text(at(msg, "id")) + ":" + text(at(v, "requestId"))
		if key == ":" || !c.usageSeen[key] {
			if key != ":" {
				c.usageSeen[key] = true
			}
			u := TurnUsage{InputTokens: u64Default(usage, "input_tokens"), OutputTokens: u64Default(usage, "output_tokens"), ThinkingTokens: u64Default(at(usage, "output_tokens_details"), "thinking_tokens"), CacheReadTokens: u64Default(usage, "cache_read_input_tokens"), CacheCreationTokens: u64Default(usage, "cache_creation_input_tokens")}
			f.usage(text(at(msg, "model")), u.InputTokens, u.OutputTokens, u.CacheReadTokens, u.CacheCreationTokens)
			f.turnUsage(&turn, u, index)
		}
	}
	blocks, _ := at(msg, "content").([]any)
	if content, ok := at(msg, "content").(string); ok {
		blocks = []any{map[string]any{"type": "text", "text": content}}
	}
	for _, b := range blocks {
		switch text(at(b, "type")) {
		case "text":
			body := text(at(b, "text"))
			if strings.TrimSpace(body) == "" {
				continue
			}
			f.pushBlock(turn, Block{Kind: "text", MD: body}, index)
			for _, url := range PRURLs(body) {
				f.artifact(ArtifactPR, nil, &url, f.turns[turn].Turn.ID, ts)
			}
		case "thinking", "redacted_thinking":
			f.thinking(turn, index)
		case "tool_use":
			c.toolUse(index, turn, b, ts)
		case "image":
			src := at(b, "source")
			media := stringOr(at(src, "media_type"), "image/png")
			if data, ok := at(src, "data").(string); ok {
				f.pushBlock(turn, Block{Kind: "image", ID: f.image(media, data), MediaType: media}, index)
			}
		default:
			f.note(&turn, SystemNote{Kind: NoteOther, Title: "assistant block: " + stringOr(at(b, "type"), "?")}, index)
		}
	}
}
func cloneTasks(tasks []TaskItem) []TaskItem {
	out := make([]TaskItem, len(tasks))
	for i, t := range tasks {
		t.ExtID = copyPtr(t.ExtID)
		t.ActiveForm = copyPtr(t.ActiveForm)
		out[i] = t
	}
	return out
}
func (c *ClaudeFolder) toolUse(index uint64, turn int, b any, ts *string) {
	f := c.f
	id := text(at(b, "id"))
	name := stringOr(at(b, "name"), "tool")
	input := at(b, "input")
	f.pushToolCall(turn, id, name, ToolKindForClaude(name), ClaudeToolTitle(name, input), input, nil, index)
	switch name {
	case "Write", "Edit", "MultiEdit", "NotebookEdit":
		if path := firstString(input, "file_path", "notebook_path"); path != nil {
			kind := ArtifactFile
			if mime := MIMEForPath(*path); mime != nil && strings.HasPrefix(*mime, "image/") {
				kind = ArtifactImage
			}
			f.artifact(kind, path, nil, f.turns[turn].Turn.ID, ts)
		}
	case "TodoWrite":
		if todos, ok := at(input, "todos").([]any); ok {
			c.tasks = []TaskItem{}
			for _, todo := range todos {
				status := TaskPending
				if s := ParseTaskItemStatus(text(at(todo, "status"))); s != nil {
					status = *s
				}
				title := "(task)"
				if p := firstString(todo, "content", "activeForm"); p != nil {
					title = *p
				}
				c.tasks = append(c.tasks, TaskItem{Title: title, Status: status, ActiveForm: stringValue(at(todo, "activeForm"))})
			}
		}
		f.pushBlock(turn, Block{Kind: "tasks", Tasks: cloneTasks(c.tasks)}, index)
	case "TaskCreate":
		subject := stringOr(at(input, "subject"), "(task)")
		c.tasks = append(c.tasks, TaskItem{Title: subject, Status: TaskPending, ActiveForm: stringValue(at(input, "activeForm"))})
		block := f.pushBlock(turn, Block{Kind: "tasks", Tasks: cloneTasks(c.tasks)}, index)
		c.taskCreates[id] = taskCreate{ref: blockRef{turn, block}, subject: subject}
	case "TaskUpdate":
		taskID := stringValue(at(input, "taskId"))
		status := ParseTaskItemStatus(text(at(input, "status")))
		for i := range c.tasks {
			item := &c.tasks[i]
			if item.ExtID != nil && taskID != nil && *item.ExtID == *taskID {
				if status != nil {
					item.Status = *status
				}
				if subject, ok := at(input, "subject").(string); ok {
					item.Title = subject
				}
				if af := stringValue(at(input, "activeForm")); af != nil {
					item.ActiveForm = af
				}
			}
		}
		f.pushBlock(turn, Block{Kind: "tasks", Tasks: cloneTasks(c.tasks)}, index)
	}
}
func (c *ClaudeFolder) system(index uint64, v any) {
	f := c.f
	switch text(at(v, "subtype")) {
	case "turn_duration":
		ms := u64Default(v, "durationMs")
		f.addDuration(ms)
		if t := f.lastTurnWithRole(RoleAssistant); t != nil {
			f.turns[*t].Turn.DurationMS = &ms
			f.touch(*t, index)
		}
	case "stop_hook_summary":
		n := u64Default(v, "hookCount")
		errors, _ := at(v, "hookErrors").([]any)
		var body *string
		if len(errors) > 0 {
			value := fmt.Sprintf("%d hook error(s)", len(errors))
			body = &value
		}
		title := "Stop hook"
		if n != 1 {
			title += fmt.Sprintf("s ×%d", n)
		}
		f.note(f.lastTurn(), SystemNote{Kind: NoteHook, Title: title, Body: body}, index)
	default:
		body := firstString(v, "content", "message", "text")
		if body != nil {
			value := Clip(*body, 500)
			body = &value
		}
		f.note(f.lastTurn(), SystemNote{Kind: NoteOther, Title: strings.ReplaceAll(stringOr(at(v, "subtype"), "system"), "_", " "), Body: body}, index)
	}
}
func ClaudeToolTitle(name string, input any) string {
	s := func(k string) string { return text(at(input, k)) }
	switch name {
	case "Bash":
		if d := s("description"); d != "" {
			return Clip(d, 120)
		}
		return FirstLine(s("command"), 120)
	case "Read", "Write", "Edit", "MultiEdit", "NotebookEdit", "NotebookRead":
		p := s("file_path")
		if p == "" {
			p = s("notebook_path")
		}
		if p == "" {
			return name
		}
		return Basename(p)
	case "Grep", "Glob":
		if p := s("pattern"); p != "" {
			return name + " " + Clip(p, 100)
		}
		return name
	case "ToolSearch":
		return "ToolSearch " + Clip(s("query"), 100)
	case "Agent", "Task":
		if d := s("description"); d != "" {
			return Clip(d, 120)
		}
		return Clip(s("subagent_type"), 80)
	case "Skill":
		command := s("command")
		if command == "" {
			command = s("skill")
		}
		return "Skill " + Clip(command, 80)
	case "WebFetch":
		return Clip(s("url"), 120)
	case "WebSearch":
		return Clip(s("query"), 120)
	case "TodoWrite":
		return "Update todos"
	case "TaskCreate":
		return Clip(s("subject"), 120)
	case "TaskUpdate":
		return "Task #" + s("taskId") + " → " + s("status")
	case "AskUserQuestion":
		return "Question for you"
	}
	if strings.HasPrefix(name, "mcp__") {
		for strings.HasPrefix(name, "mcp__") {
			name = strings.TrimPrefix(name, "mcp__")
		}
		return strings.ReplaceAll(name, "__", " · ")
	}
	return name
}
func firstString(v any, keys ...string) *string {
	for _, key := range keys {
		if s := stringValue(at(v, key)); s != nil {
			return s
		}
	}
	return nil
}
func stringOr(v any, fallback string) string {
	if s, ok := v.(string); ok {
		return s
	}
	return fallback
}
func u64Default(v any, key string) uint64 {
	if n := U64Of(v, key); n != nil {
		return *n
	}
	return 0
}
func floatValue(v any) *float64 {
	switch n := v.(type) {
	case interface{ String() string }:
		f, err := strconv.ParseFloat(n.String(), 64)
		if err == nil {
			return &f
		}
	}
	return nil
}

func (c *ClaudeFolder) intoFolded() Folded { return c.f.finish(c.count) }
