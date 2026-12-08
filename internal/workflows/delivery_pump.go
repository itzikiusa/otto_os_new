package workflows

import (
	"context"
	"log/slog"
	"os"
	"otto/internal/channels"
	"otto/internal/redact"
	"otto/internal/textutil"
	"strings"
	"sync"
	"unicode/utf8"
)

const workflowProgressFileCap = 1024 * 1024
const workflowProgressFileSuffix = "\n… [truncated for chat — the full file is in the run's context directory]"

type workflowProgressItem struct {
	name, text string
	file       bool
}

// Source ProgressSink uses an unbounded ordered queue. Posts never wait for an
// outbound send; Close fences posts and joins the actual one-adapter pump. The
// captured service context cancels requests at owner shutdown, not on ordinary
// run cancellation (whose progress must drain before the final result).
type workflowProgress struct {
	ctx    context.Context
	mu     sync.Mutex
	queue  []workflowProgressItem
	closed bool
	wake   chan struct{}
	done   chan struct{}
}

func newWorkflowProgress(ctx context.Context, host *WorkflowChannelHost, target *WorkflowChatTarget) *workflowProgress {
	if ctx == nil || host == nil || target == nil {
		return nil
	}
	captured := *host
	destination := *target
	destination.Thread = copyPtr(target.Thread)
	p := &workflowProgress{ctx: ctx, wake: make(chan struct{}, 1), done: make(chan struct{})}
	go p.run(captured, destination)
	return p
}
func (p *workflowProgress) signal() {
	select {
	case p.wake <- struct{}{}:
	default:
	}
}
func (p *workflowProgress) post(item workflowProgressItem) {
	if p == nil {
		return
	}
	p.mu.Lock()
	if !p.closed {
		p.queue = append(p.queue, item)
		p.signal()
	}
	p.mu.Unlock()
}
func (p *workflowProgress) Post(text string) { p.post(workflowProgressItem{text: text}) }
func (p *workflowProgress) PostStepFile(files *RunContextFiles, base string) {
	if p == nil || files == nil {
		return
	}
	path := files.StepMDPath(base)
	if path == nil {
		return
	}
	raw, err := os.ReadFile(*path)
	if err != nil || !utf8.Valid(raw) {
		return
	}
	text := string(raw)
	if len(text) > workflowProgressFileCap {
		text = textutil.ClipBytesOnCharBoundary(text, workflowProgressFileCap) + workflowProgressFileSuffix
	}
	p.post(workflowProgressItem{name: base + ".md", text: text, file: true})
}
func (p *workflowProgress) Close() {
	if p == nil {
		return
	}
	p.mu.Lock()
	p.closed = true
	p.signal()
	p.mu.Unlock()
	<-p.done
}
func (p *workflowProgress) next() (workflowProgressItem, bool) {
	for {
		p.mu.Lock()
		if len(p.queue) > 0 {
			item := p.queue[0]
			p.queue[0] = workflowProgressItem{}
			p.queue = p.queue[1:]
			if len(p.queue) == 0 {
				p.queue = nil
			}
			p.mu.Unlock()
			return item, true
		}
		closed := p.closed
		p.mu.Unlock()
		if closed {
			return workflowProgressItem{}, false
		}
		<-p.wake
	}
}
func (p *workflowProgress) run(host WorkflowChannelHost, target WorkflowChatTarget) {
	defer close(p.done)
	var adapter channels.Adapter
	if integration, err := host.Integrations.Get(p.ctx, target.WorkspaceID, target.Channel); err == nil && integration != nil {
		adapter = host.Transports.BuildAdapter(p.ctx, host.Secrets, *integration)
	}
	for {
		item, ok := p.next()
		if !ok {
			return
		}
		if adapter == nil {
			continue
		}
		text := redact.RedactText(item.text).Value
		if item.file {
			if err := adapter.Upload(p.ctx, target.Chat, target.Thread, item.name, []byte(text)); err != nil {
				slog.Debug("workflow progress upload failed", "name", item.name, "error", err)
			}
		} else if strings.TrimSpace(target.Chat) != "" {
			_, _ = adapter.SendFormatted(p.ctx, target.Chat, target.Thread, text)
		}
	}
}
