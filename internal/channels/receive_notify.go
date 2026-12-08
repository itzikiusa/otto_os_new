package channels

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"otto/internal/channelmodel"
	"otto/internal/channelsrepo"
	"otto/internal/events"
	"otto/internal/secrets"
	"otto/internal/settings"
	"otto/internal/state"
	"strings"
	"sync"
)

const NotifySelfImprovement = "channels.notify_self_improvement"
const NotifyInsightReady = "channels.notify_insight_ready"
const NotifySwarmDone = "channels.notify_swarm_done"
const NotifyReviewDone = "channels.notify_review_done"
const NotifyBudgetExceeded = "channels.notify_budget_exceeded"

func describeChannelTarget(s string) string {
	if strings.HasSuffix(s, ".md") {
		return "memory `" + s + "`"
	}
	return "skill `" + s + "`"
}
func channelMoney(f float64) string {
	if math.IsNaN(f) {
		return "NaN"
	}
	if math.IsInf(f, 1) {
		return "inf"
	}
	if math.IsInf(f, -1) {
		return "-inf"
	}
	return fmt.Sprintf("%.2f", f)
}
func classifyChannelNotification(e events.Event) (key string, workspace *string, text string, ok bool) {
	switch v := e.(type) {
	case events.ImprovementEditApplied:
		key = NotifySelfImprovement
		workspace = &v.WorkspaceID
		text = "Self-improvement: " + describeChannelTarget(v.TargetRef) + " — applied"
	case events.ImprovementApprovalPending:
		key = NotifySelfImprovement
		workspace = &v.WorkspaceID
		text = "Self-improvement: proposed edit to " + describeChannelTarget(v.TargetRef) + " — needs approval"
	case events.ImprovementRunFinished:
		if v.Applied == 0 && v.Pending == 0 {
			return
		}
		key = NotifySelfImprovement
		workspace = &v.WorkspaceID
		text = fmt.Sprintf("Self-improvement run: %d applied, %d queued", v.Applied, v.Pending)
	case events.ReviewChanged:
		if v.Status != "done" && v.Status != "error" {
			return
		}
		key = NotifyReviewDone
		workspace = &v.WorkspaceID
		label := "done"
		if v.Status == "error" {
			label = "failed"
		}
		text = "Code review " + label
	case events.SwarmStatus:
		label := ""
		switch v.Status {
		case "done":
			label = "completed"
		case "aborted":
			label = "aborted"
		case "failed":
			label = "failed"
		default:
			return
		}
		key = NotifySwarmDone
		workspace = &v.WorkspaceID
		text = "Agent swarm `" + v.SwarmID + "` " + label
	case events.InsightReady:
		key = NotifyInsightReady
		text = "Insights report ready: " + v.Period
	case events.BudgetExceeded:
		if v.Direction != "exceeded" {
			return
		}
		key = NotifyBudgetExceeded
		workspace = &v.WorkspaceID
		text = "Budget exceeded: " + v.Provider + " spent $" + channelMoney(float64(v.SpendUSD)) + " (cap $" + channelMoney(float64(v.CapUSD)) + ")"
	default:
		return
	}
	ok = true
	return
}

type ChannelNotifierOptions struct {
	Store      *state.Store
	Secrets    secrets.SecretStore
	Events     *events.Bus
	Transports *Transports
}
type ChannelNotifier struct {
	ctx          context.Context
	cancel       context.CancelFunc
	done         chan struct{}
	once         sync.Once
	subscription *events.Subscription
	options      ChannelNotifierOptions
}

// NewChannelNotifier subscribes once and owns its cancel/join. Per-event flags
// are read uncached; best-effort sends never block the producer's event bus.
func NewChannelNotifier(ctx context.Context, o ChannelNotifierOptions) (*ChannelNotifier, error) {
	if ctx == nil || o.Store == nil || bridgeNil(o.Secrets) || o.Events == nil || !o.Transports.Ready() {
		return nil, errors.New("channel notifier requires lifecycle, store, secrets, event bus and transports")
	}
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	ctx, cancel := context.WithCancel(ctx)
	n := &ChannelNotifier{ctx: ctx, cancel: cancel, done: make(chan struct{}), subscription: o.Events.Subscribe(), options: o}
	go n.run()
	return n, nil
}
func (n *ChannelNotifier) Close() { n.once.Do(n.cancel); <-n.done }
func (n *ChannelNotifier) run() {
	defer close(n.done)
	defer n.subscription.Close()
	for {
		e, err := n.subscription.Recv(n.ctx)
		if err != nil {
			var lagged *events.LaggedError
			if errors.As(err, &lagged) {
				continue
			}
			return
		}
		key, workspace, text, ok := classifyChannelNotification(e)
		if !ok {
			continue
		}
		raw, err := settings.New(n.options.Store).Get(n.ctx, key)
		if err != nil || !bytes.Equal(bytes.TrimSpace(raw), []byte("true")) {
			continue
		}
		all, err := channelsrepo.NewIntegrationsRepo(n.options.Store).ListAllEnabled(n.ctx)
		if err != nil {
			continue
		}
		for _, i := range all {
			if workspace != nil && i.WorkspaceID != *workspace {
				continue
			}
			chat := strings.TrimSpace(i.ChannelID)
			if chat == "" {
				continue
			}
			a := n.options.Transports.BuildAdapter(n.ctx, n.options.Secrets, i)
			if a != nil {
				_, _ = a.Send(n.ctx, chat, nil, text)
			}
		}
	}
}

// SendChannelTo is the source formatted proactive thread reply, using the same
// fixed secret references and shared actual transport factory as notifications.
func SendChannelTo(ctx context.Context, t *Transports, s secrets.SecretStore, i channelmodel.Integration, chat string, thread *string, text string) bool {
	if strings.TrimSpace(chat) == "" || t == nil || bridgeNil(s) {
		return false
	}
	a := t.BuildAdapter(ctx, s, i)
	if a == nil {
		return false
	}
	_, err := a.SendFormatted(ctx, chat, thread, text)
	return err == nil
}
