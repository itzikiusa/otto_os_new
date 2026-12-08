package transcript

func copyPtr[T any](value *T) *T {
	if value == nil {
		return nil
	}
	v := *value
	return &v
}
func cloneAny(v any) any {
	switch x := v.(type) {
	case []any:
		out := make([]any, len(x))
		for i, v := range x {
			out[i] = cloneAny(v)
		}
		return out
	case map[string]any:
		out := map[string]any{}
		for k, v := range x {
			out[k] = cloneAny(v)
		}
		return out
	}
	return v
}
func cloneResult(r *ToolResult) *ToolResult {
	if r == nil {
		return nil
	}
	out := *r
	out.Text = copyPtr(r.Text)
	out.Patch = copyPtr(r.Patch)
	out.FilePath = copyPtr(r.FilePath)
	out.ImageIDs = append([]string{}, r.ImageIDs...)
	return &out
}
func cloneArtifact(a Artifact) Artifact {
	a.Path = copyPtr(a.Path)
	a.URL = copyPtr(a.URL)
	a.MIME = copyPtr(a.MIME)
	a.ProducedAt = copyPtr(a.ProducedAt)
	return a
}
func cloneBlock(b Block) Block {
	b.Alt = copyPtr(b.Alt)
	b.Input = cloneAny(b.Input)
	b.Result = cloneResult(b.Result)
	b.Status = copyPtr(b.Status)
	if b.Tasks != nil {
		tasks := make([]TaskItem, len(b.Tasks))
		for i, t := range b.Tasks {
			t.ExtID = copyPtr(t.ExtID)
			t.ActiveForm = copyPtr(t.ActiveForm)
			tasks[i] = t
		}
		b.Tasks = tasks
	}
	b.Artifact = cloneArtifact(b.Artifact)
	b.Note.Body = copyPtr(b.Note.Body)
	return b
}
func cloneNotes(notes []SystemNote) []SystemNote {
	out := make([]SystemNote, len(notes))
	for i, n := range notes {
		n.Body = copyPtr(n.Body)
		out[i] = n
	}
	return out
}
func cloneTurn(t Turn) Turn {
	t.TS = copyPtr(t.TS)
	t.DurationMS = copyPtr(t.DurationMS)
	t.Model = copyPtr(t.Model)
	t.Usage = copyPtr(t.Usage)
	blocks := make([]Block, len(t.Blocks))
	for i, b := range t.Blocks {
		blocks[i] = cloneBlock(b)
	}
	t.Blocks = blocks
	t.System = cloneNotes(t.System)
	return t
}
func cloneStats(s Stats) Stats {
	s.CostUSD = copyPtr(s.CostUSD)
	s.InputTokens = copyPtr(s.InputTokens)
	s.OutputTokens = copyPtr(s.OutputTokens)
	s.DurationMS = copyPtr(s.DurationMS)
	return s
}
func cloneSubagents(metas []SubagentMeta) []SubagentMeta {
	out := make([]SubagentMeta, len(metas))
	for i, m := range metas {
		m.ParentAgentID = copyPtr(m.ParentAgentID)
		m.Model = copyPtr(m.Model)
		m.ToolUseID = copyPtr(m.ToolUseID)
		out[i] = m
	}
	return out
}
