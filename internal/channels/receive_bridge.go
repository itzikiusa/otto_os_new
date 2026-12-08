package channels

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"sync"
	"time"

	"otto/internal/channelmodel"
	"otto/internal/meta"
	"otto/internal/orderedjson"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/state"
	"otto/internal/workspaces"
)

const bridgeMapCap = 1024
const bridgeQueuedAfter = 5 * time.Second
const bridgeIdlePoll = 5 * time.Second
const bridgeQueuedReply = "⏳ Queued behind the turn that is still running — this message goes in as soon as it finishes."
const bridgeEditReply = "✏️ Edits aren't re-run — send a new message to start or re-trigger this."
const bridgeDeliveryFailed = "Otto couldn't deliver this message to the agent session. Please try again, or check the Otto app."
const bridgeCreateFailed = "Otto couldn't start an agent session for this message. Please try again, or check the Otto app."

// BridgeMirror is the shared real transcript mirror. Bridge borrows its lifetime.
type BridgeMirror interface {
	Attach(context.Context, string, Adapter, string, *string, bool) error
	BeginTurn(string)
	WaitTurnDone(context.Context, string, time.Duration) error
	Cancel(string)
}

// ChannelTriggerInput carries the original source text before trusted wrapping.
// Optional hooks are implemented by their actual host runtimes, never inferred
// from chat content by this router.
type ChannelTriggerInput struct {
	WorkspaceID, Channel, Chat, User, Text string
	Thread                                 *string
}
type ChannelTriggerAck struct{ Reply string }
type ChannelSwarmTrigger interface {
	TryLaunch(context.Context, ChannelTriggerInput) *ChannelTriggerAck
}
type ChannelRunTrigger interface {
	Handle(context.Context, ChannelTriggerInput) *ChannelTriggerAck
}
type ChannelWorkflowTrigger interface {
	TryControl(context.Context, ChannelTriggerInput) *ChannelTriggerAck
	TryStart(context.Context, ChannelTriggerInput) *ChannelTriggerAck
}
type BridgeOptions struct {
	Store      *state.Store
	Manager    *sessionmanager.Manager
	RootUserID string
	Mirror     BridgeMirror
	Admission  *InboundAdmission
	Health     *ListenerHealth
	Swarm      ChannelSwarmTrigger
	Run        ChannelRunTrigger
	Workflow   ChannelWorkflowTrigger
}
type bridgeKey struct {
	workspace, channel, chat, thread string
	hasThread                        bool
}

func bridgeConversation(c channelmodel.Channel, m Inbound) bridgeKey {
	k := bridgeKey{workspace: m.WorkspaceID, channel: string(c), chat: m.Chat}
	if m.Thread != nil {
		k.thread = *m.Thread
		k.hasThread = true
	}
	return k
}
func (k bridgeKey) threadPointer() *string {
	if !k.hasThread {
		return nil
	}
	s := k.thread
	return &s
}

// Bridge owns admitted routing and submit work. Listener generation changes do
// not abort accepted messages; Close fences admission, cancels and joins them.
type Bridge struct {
	ctx                    context.Context
	cancel                 context.CancelFunc
	manager                *sessionmanager.Manager
	store                  *state.Store
	root                   string
	mirror                 BridgeMirror
	admission              *InboundAdmission
	health                 *ListenerHealth
	swarm                  ChannelSwarmTrigger
	run                    ChannelRunTrigger
	workflow               ChannelWorkflowTrigger
	mu                     sync.Mutex
	closed                 bool
	tasks                  sync.WaitGroup
	sessions               map[bridgeKey]string
	ingress, conversations receiveFIFO[bridgeKey]
	turns                  receiveFIFO[bridgeKey]
}

func bridgeNil(v any) bool {
	if v == nil {
		return true
	}
	r := reflect.ValueOf(v)
	switch r.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return r.IsNil()
	}
	return false
}
func NewBridge(ctx context.Context, o BridgeOptions) (*Bridge, error) {
	if ctx == nil || o.Store == nil || o.Manager == nil || bridgeNil(o.Mirror) || o.Admission == nil || o.RootUserID == "" {
		return nil, errors.New("channel bridge requires lifecycle, store, manager, mirror, root user and shared admission")
	}
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	ctx, cancel := context.WithCancel(ctx)
	if o.Health == nil {
		o.Health = DefaultListenerHealth()
	}
	return &Bridge{ctx: ctx, cancel: cancel, store: o.Store, manager: o.Manager, root: o.RootUserID, mirror: o.Mirror, admission: o.Admission, health: o.Health, swarm: o.Swarm, run: o.Run, workflow: o.Workflow, sessions: make(map[bridgeKey]string)}, nil
}
func (b *Bridge) Close()                        { b.mu.Lock(); b.closed = true; b.cancel(); b.mu.Unlock(); b.tasks.Wait() }
func (b *Bridge) UsesStore(s *state.Store) bool { return b.store == s }
func (b *Bridge) Admission() *InboundAdmission  { return b.admission }
func (b *Bridge) Submit(i channelmodel.Integration, a Adapter, m Inbound, p *WorkPermit) bool {
	return b.SubmitPrepared(i, a, m, p, func(context.Context) (Inbound, bool) { return m, true })
}
func (b *Bridge) SubmitPrepared(i channelmodel.Integration, a Adapter, m Inbound, p *WorkPermit, prepare func(context.Context) (Inbound, bool)) bool {
	if bridgeNil(a) || p == nil || prepare == nil {
		return false
	}
	b.mu.Lock()
	if b.closed || b.ctx.Err() != nil {
		b.mu.Unlock()
		return false
	}
	var ingress *receiveTicket[bridgeKey]
	if !isInboundControl(m.Text, m.Edited) {
		ingress = b.ingress.reserve(bridgeConversation(a.Channel(), m))
	}
	b.tasks.Add(1)
	b.mu.Unlock()
	go func() {
		defer b.tasks.Done()
		defer p.Close()
		if ingress != nil {
			defer ingress.Close()
		}
		ready, ok := prepare(b.ctx)
		if !ok || b.ctx.Err() != nil {
			return
		}
		if ingress != nil && ingress.Wait(b.ctx) != nil {
			return
		}
		b.handle(b.ctx, i, a, ready, ingress)
	}()
	return true
}
func (b *Bridge) mapSession(k bridgeKey, id string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.sessions) >= bridgeMapCap {
		if _, ok := b.sessions[k]; !ok {
			clear(b.sessions)
		}
	}
	b.sessions[k] = id
}
func (b *Bridge) unmap(k bridgeKey) { b.mu.Lock(); delete(b.sessions, k); b.mu.Unlock() }
func (b *Bridge) liveSessions(ctx context.Context, workspace string) ([]sessionmodel.Session, error) {
	no := false
	kind, source := "agent", "channel"
	return b.manager.ListFiltered(ctx, []sessionsrepo.Scope{{WorkspaceID: workspace}}, sessionsrepo.ListFilter{Archived: &no, Kind: &kind, Source: &source})
}

// Caller holds this conversation's queue ticket; map lock never covers IO.
func (b *Bridge) lookupLiveSession(ctx context.Context, k bridgeKey) string {
	id, _ := b.lookupSessionChecked(ctx, k)
	return id
}
func (b *Bridge) detachConversation(ctx context.Context, k bridgeKey) error {
	ticket := b.conversations.reserve(k)
	defer ticket.Close()
	if e := ticket.Wait(ctx); e != nil {
		return e
	}
	id, e := b.lookupSessionChecked(ctx, k)
	if e != nil {
		return e
	}
	if id == "" {
		return nil
	}
	if _, e = b.manager.UpdateMeta(ctx, id, json.RawMessage(`{"channel_detached":true}`)); e != nil {
		return e
	}
	if e = b.markConversationDetached(ctx, k, id, true); e != nil {
		return e
	}
	b.unmap(k)
	b.mirror.Cancel(id)
	return nil
}
func bridgeProvider(preferred, workspace, global string, names []string) string {
	p := meta.ResolveProvider([]string{preferred, workspace, global})
	if inheritedRawShell(preferred, p) {
		return meta.FallbackProvider
	}
	for _, n := range names {
		if n == p {
			return p
		}
	}
	return meta.FallbackProvider
}
func bridgeWorkspaceDefault(v any) string {
	if o, ok := v.(*orderedjson.Object); ok {
		x, _ := o.Get("default_provider")
		return meta.GlobalDefault(x)
	}
	return meta.WorkspaceDefault(v)
}
func bridgeLabel(c channelmodel.Channel) string {
	switch c {
	case channelmodel.Slack:
		return "Slack"
	case channelmodel.Telegram:
		return "Telegram"
	default:
		return "Webhook"
	}
}
func (b *Bridge) handle(ctx context.Context, i channelmodel.Integration, a Adapter, m Inbound, ingress *receiveTicket[bridgeKey]) {
	if !IntegrationAdmits(i, m.User) {
		b.health.Rejected(m.WorkspaceID, a.Channel(), m.User, m.UserName)
		return
	}
	fresh := !m.Edited
	trim := strings.TrimSpace(m.Text)
	if fresh && a.Channel() != channelmodel.Webhook && strings.HasPrefix(trim, "/") && b.handleCommand(ctx, a, m, trim) {
		return
	}
	_, e := workspaces.New(b.store).Get(ctx, m.WorkspaceID)
	if e != nil {
		return
	}
	input := ChannelTriggerInput{WorkspaceID: m.WorkspaceID, Channel: string(a.Channel()), Chat: m.Chat, Thread: m.Thread, User: m.User, Text: m.Text}
	var ack *ChannelTriggerAck
	if fresh && a.Channel() != channelmodel.Webhook {
		if b.swarm != nil {
			ack = b.swarm.TryLaunch(ctx, input)
		}
		if ack == nil && b.run != nil {
			ack = b.run.Handle(ctx, input)
		}
	}
	if fresh && ack == nil && b.workflow != nil {
		ack = b.workflow.TryControl(ctx, input)
		if ack == nil {
			ack = b.workflow.TryStart(ctx, input)
		}
	}
	if ack != nil {
		_, _ = a.SendFormatted(ctx, m.Chat, m.Thread, ack.Reply)
		return
	}
	if m.Edited {
		m.Text = editPrompt(m.Text)
	}
	k := bridgeConversation(a.Channel(), m)
	conv := b.conversations.reserve(k)
	defer conv.Close()
	if conv.Wait(ctx) != nil {
		return
	}
	id, lookupError := b.lookupSessionChecked(ctx, k)
	if lookupError != nil {
		_, _ = a.SendNotice(ctx, m.Chat, m.Thread, bridgeDeliveryFailed)
		return
	}
	history := ""
	if !editForwards(m.Edited, id != "") {
		conv.Close()
		_, _ = a.SendNotice(ctx, m.Chat, m.Thread, bridgeEditReply)
		return
	}
	if id != "" {
		binding, readError := b.conversationBinding(ctx, k)
		if readError != nil {
			_, _ = a.SendNotice(ctx, m.Chat, m.Thread, bridgeDeliveryFailed)
			return
		}
		if binding != nil && binding.NeedsHistory {
			history, readError = channelThreadContext(ctx, a, m)
			if readError != nil {
				_, _ = a.SendNotice(ctx, m.Chat, m.Thread, bridgeCreateFailed)
				return
			}
		}
		_ = b.manager.TouchActivity(ctx, id)
	} else {
		var createError error
		id, history, createError = b.createConversationSession(ctx, i, a, m)
		if createError != nil {
			conv.Close()
			_, _ = a.SendNotice(ctx, m.Chat, m.Thread, bridgeCreateFailed)
			return
		}
	}
	turn := b.turns.reserve(k)
	conv.Close()
	defer turn.Close()
	// Source drops the ingress reservation after routing, not after final reply.
	// The turn queue position is already fixed while the conversation is locked.
	if acquireChannelTurn(ctx, turn, bridgeQueuedAfter, func() { _, _ = a.SendNotice(ctx, m.Chat, m.Thread, bridgeQueuedReply) }) != nil {
		return
	}
	prompt := bridgePrompt(i, a.Channel(), m)
	if ingress != nil {
		ingress.Close()
	}
	b.submitToAgent(ctx, id, i, a, m, prompt, history)
}

var _ PreparedInboundSink = (*Bridge)(nil)
var _ BridgeMirror = (*Mirror)(nil)

// RootUserID is the actual captured owner used for root-authenticated channel runs.
func (b *Bridge) RootUserID() string { return b.root }
