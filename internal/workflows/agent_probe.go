package workflows

import (
	"otto/internal/agentrun"
	"otto/internal/transcript"
	"path/filepath"
)

// The workflow activity observer intentionally uses the source default Claude
// project root. The actual turn oracle separately resolves provider/account roots
// through its manager; changing this observer to those roots would change source.
type agentStepProbe struct {
	sid, psid, project, main string
	tail                     *transcript.ClaudeTail
	metas                    agentrun.SubagentMetaCache
}

func newAgentStepProbe(sid, cwd, psid, home string) *agentStepProbe {
	if real, e := filepath.EvalSymlinks(cwd); e == nil {
		if abs, e := filepath.Abs(real); e == nil {
			cwd = abs
		}
	}
	project := filepath.Join(transcript.DefaultClaudeRoot(home), transcript.EncodeCWD(cwd))
	main := filepath.Join(project, psid+".jsonl")
	return &agentStepProbe{sid: sid, psid: psid, project: project, main: main, tail: transcript.NewClaudeTail(main)}
}
func (p *agentStepProbe) poll() *agentStepSnapshot {
	scan := p.tail.Poll()
	if scan == nil {
		return nil
	}
	subdir := filepath.Join(p.project, p.psid, "subagents")
	return &agentStepSnapshot{Subagents: agentrun.SubagentsCached(p.project, p.psid, scan, &p.metas), Progress: agentrun.ProgressStamp(p.main, &subdir, nil)}
}
