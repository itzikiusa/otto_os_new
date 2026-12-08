package workflows

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"otto/internal/cadence"
	"otto/internal/chronotime"
	"otto/internal/events"
	"otto/internal/expr"
	"otto/internal/orderedjson"
	"strings"
	"sync"
	"time"
)

const TriggerScanInterval = 60 * time.Second

type TriggerRuntimeOptions struct {
	Clock  Clock
	Logger *slog.Logger
}

// TriggerRuntime owns only trigger workers and their active admissions. It
// borrows the one concrete workflow service and its exact DAOs/bus. Construction
// performs no automatic firing, recovery or adoption of copied enabled rows.
type TriggerRuntime struct {
	service             *Service
	ctx                 context.Context
	cancel              context.CancelFunc
	stopService         func() bool
	clock               Clock
	logger              *slog.Logger
	mu                  sync.Mutex
	started, closed     bool
	operations, workers sync.WaitGroup
	closeOnce           sync.Once
}

func NewTriggerRuntime(parent context.Context, service *Service, options TriggerRuntimeOptions) (*TriggerRuntime, error) {
	if parent == nil || service == nil || service.o.Store == nil || service.o.Triggers == nil || service.o.Events == nil {
		return nil, invalid("trigger runtime requires the actual workflow service and lifecycle")
	}
	service.mu.Lock()
	closed := service.closed || service.ctx.Err() != nil
	service.mu.Unlock()
	if closed {
		return nil, conflict("workflow service is shutting down")
	}
	ctx, cancel := context.WithCancel(parent)
	r := &TriggerRuntime{service: service, ctx: ctx, cancel: cancel, clock: options.Clock, logger: options.Logger}
	if r.clock == nil {
		r.clock = service.o.Clock
	}
	if r.logger == nil {
		r.logger = slog.Default()
	}
	r.stopService = context.AfterFunc(service.ctx, cancel)
	return r, nil
}
func (r *TriggerRuntime) begin(ctx context.Context) (context.Context, func(), error) {
	r.mu.Lock()
	if r.closed || r.ctx.Err() != nil {
		r.mu.Unlock()
		return nil, nil, conflict("workflow trigger runtime is shutting down")
	}
	r.operations.Add(1)
	r.mu.Unlock()
	owned, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(r.ctx, cancel)
	done := func() { stop(); cancel(); r.operations.Done() }
	if e := owned.Err(); e != nil {
		done()
		return nil, nil, e
	}
	return owned, done, nil
}
func (r *TriggerRuntime) Close() {
	if r == nil {
		return
	}
	r.closeOnce.Do(func() {
		r.mu.Lock()
		r.closed = true
		r.cancel()
		r.mu.Unlock()
		r.workers.Wait()
		r.operations.Wait()
		r.stopService()
	})
}

// Start is explicit. The host must finish copied-state/adoption/recovery gates
// before enabling actual schedule/event execution. Subscribe before returning so
// an event immediately published by the caller cannot fall into a startup gap.
func (r *TriggerRuntime) Start() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed || r.ctx.Err() != nil {
		return conflict("workflow trigger runtime is shutting down")
	}
	if r.started {
		return nil
	}
	r.started = true
	subscription := r.service.o.Events.Subscribe()
	r.workers.Add(2)
	go func() { defer r.workers.Done(); defer subscription.Close(); r.listen(subscription) }()
	go func() { defer r.workers.Done(); r.supervise() }()
	return nil
}
func (r *TriggerRuntime) supervise() {
	for r.ctx.Err() == nil {
		now, e := chronotime.FromTime(r.clock.Now())
		if e == nil {
			e = r.TickSchedules(r.ctx, now)
		}
		if e != nil && r.ctx.Err() == nil {
			r.logger.Warn("workflow trigger scheduler tick", "error", e)
		}
		if sleep(r.ctx, r.clock, TriggerScanInterval) != nil {
			return
		}
	}
}
func (r *TriggerRuntime) listen(subscription *events.Subscription) {
	for r.ctx.Err() == nil {
		event, e := subscription.Recv(r.ctx)
		if e != nil {
			var lag *events.LaggedError
			if errors.As(e, &lag) {
				r.logger.Warn("workflow event-trigger listener lagged", "events", lag.Skipped)
				continue
			}
			return
		}
		if r.ctx.Err() != nil {
			return
		}
		if e = r.HandleEvent(r.ctx, event); e != nil && r.ctx.Err() == nil {
			r.logger.Warn("workflow event-trigger listener", "error", e)
		}
	}
}
func scheduleTriggerDue(trigger WorkflowTrigger, now chronotime.Time) bool {
	fields := bindingFields(trigger.Spec)
	var last *chronotime.Time
	if text, ok := stringSpec(fields, "last_run"); ok {
		if stamp, e := chronotime.ParseRFC3339(text); e == nil {
			last = &stamp
		}
	}
	last = cadence.EffectiveCursor(trigger.Spec, last, trigger.ArmedAt)
	zone, _ := stringSpec(fields, "timezone")
	return cadence.IsDueSince(trigger.Spec, last, &trigger.CreatedAt, now, cadence.TaskTZ(zone))
}
func triggerRunInput(spec json.RawMessage, kind, eventKind string) json.RawMessage {
	out := orderedjson.New()
	out.Set("trigger", kind)
	if eventKind != "" {
		out.Set("event_kind", eventKind)
	}
	fields := bindingFields(spec)
	for _, key := range []string{"prompt", "result_channel", "result_chat", "result_thread", "result_webhook"} {
		if text, ok := stringSpec(fields, key); ok && strings.TrimSpace(text) != "" {
			out.Set(key, text)
		}
	}
	return encodeRaw(out)
}
func (r *TriggerRuntime) TickSchedules(ctx context.Context, now chronotime.Time) error {
	// Source cancellation is a successful no-op, including a tick parked in its
	// first database await. It must not consume the durable occurrence.
	if ctx.Err() != nil || r.ctx.Err() != nil {
		return nil
	}
	ctx, done, e := r.begin(ctx)
	if e != nil {
		if r.ctx.Err() != nil || errors.Is(e, context.Canceled) || errors.Is(e, context.DeadlineExceeded) {
			return nil
		}
		return e
	}
	defer done()
	triggers, e := r.service.o.Triggers.ListEnabledByKind(ctx, "schedule")
	if e != nil {
		if ctx.Err() != nil || r.ctx.Err() != nil {
			return nil
		}
		return e
	}
	for _, trigger := range triggers {
		if ctx.Err() != nil || r.ctx.Err() != nil {
			return nil
		}
		if !scheduleTriggerDue(trigger, now) {
			continue
		}
		wf, e := r.service.o.Store.Get(ctx, trigger.WorkflowID)
		if e != nil {
			continue
		}
		if _, e = r.service.o.Workspaces.Get(ctx, wf.WorkspaceID); e != nil {
			continue
		}
		active, e := r.service.o.Store.HasActiveRun(ctx, wf.ID)
		if e != nil {
			r.logger.Warn("workflow scheduler active-run check", "error", e)
			continue
		}
		if active {
			continue
		}
		input := triggerRunInput(trigger.Spec, "schedule", "")
		if ctx.Err() != nil || r.ctx.Err() != nil {
			return nil
		}
		run, e := r.service.o.Triggers.ClaimScheduledRun(ctx, trigger, wf.WorkspaceID, input, now.RFC3339())
		if e != nil {
			r.logger.Warn("workflow scheduler admit run", "error", e)
			continue
		}
		if run == nil {
			continue
		}
		// A committed row racing shutdown remains pending, for explicit boot recovery.
		if ctx.Err() != nil || r.ctx.Err() != nil {
			return nil
		}
		if _, e = r.service.StartAdmitted(ctx, run.ID); e != nil {
			r.logger.Warn("workflow scheduler start admitted run", "error", e)
		}
	}
	return nil
}
func triggerEventKind(event events.Event) (string, *string) {
	if event == nil {
		return "", nil
	}
	// Events arriving from the real bus are owned enum clones. Clone also
	// normalizes ordinary non-nil pointers to the same typed enum values.
	switch e := event.Clone().(type) {
	case events.ReviewChanged:
		return "review_changed", &e.WorkspaceID
	case events.BudgetExceeded:
		return "budget_exceeded", &e.WorkspaceID
	case events.ProductChanged:
		return "product_changed", &e.WorkspaceID
	case events.SwarmStatus:
		return "swarm_status", &e.WorkspaceID
	case events.ImprovementRunFinished:
		return "improvement_run_finished", &e.WorkspaceID
	case events.InsightReady:
		return "insight_ready", nil
	}
	return "", nil
}
func triggerFilterMatches(filter, payload json.RawMessage) bool {
	value, e := orderedjson.Decode(filter)
	if e != nil {
		return true
	}
	object, ok := value.(*orderedjson.Object)
	if !ok {
		return true
	}
	decoded, e := orderedjson.Decode(payload)
	if e != nil {
		return false
	}
	fields, ok := decoded.(*orderedjson.Object)
	if !ok {
		return object.Len() == 0
	}
	matches := true
	object.Range(func(key string, expected any) bool {
		actual, ok := fields.Get(key)
		matches = ok && expr.ValueEqual(expected, actual)
		return matches
	})
	return matches
}
func (r *TriggerRuntime) HandleEvent(ctx context.Context, event events.Event) error {
	ctx, done, e := r.begin(ctx)
	if e != nil {
		return e
	}
	defer done()
	kind, workspace := triggerEventKind(event)
	if kind == "" {
		return nil
	}
	payload, e := json.Marshal(event)
	if e != nil {
		payload = json.RawMessage("null")
	}
	triggers, e := r.service.o.Triggers.ListEnabledByKind(ctx, "event")
	if e != nil {
		return e
	}
	for _, trigger := range triggers {
		if ctx.Err() != nil || r.ctx.Err() != nil {
			return nil
		}
		fields := bindingFields(trigger.Spec)
		declared, _ := stringSpec(fields, "event_kind")
		if declared != kind || !triggerFilterMatches(fields["filter_json"], payload) {
			continue
		}
		wf, e := r.service.o.Store.Get(ctx, trigger.WorkflowID)
		if e != nil {
			continue
		}
		if workspace != nil && *workspace != wf.WorkspaceID {
			continue
		}
		active, e := r.service.o.Store.HasActiveRun(ctx, wf.ID)
		if e != nil {
			r.logger.Warn("workflow event active-run check", "error", e)
			continue
		}
		if active {
			continue
		}
		input := triggerRunInput(trigger.Spec, "event", kind)
		if ctx.Err() != nil || r.ctx.Err() != nil {
			return nil
		}
		if _, e = r.service.StartTrigger(ctx, trigger, wf, input); e != nil {
			r.logger.Warn("workflow event start admitted run", "error", e)
		}
	}
	return nil
}
