// Package handover owns source handover deliveries and their background work.
package handover

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/handovertext"
	"otto/internal/identity"
	"otto/internal/orderedjson"
	"otto/internal/serdejson"
	"otto/internal/sessionmodel"
	"strings"
	"sync"
	"time"
)

type Manager interface {
	Get(context.Context, string) (sessionmodel.Session, error)
	UpdateMeta(context.Context, string, json.RawMessage) (sessionmodel.Session, error)
	Archive(context.Context, string) (sessionmodel.Session, error)
	SubmitText(context.Context, string, string) error
}
type Authority interface {
	Editor(context.Context, identity.User, string) error
	Owner(context.Context, identity.User, sessionmodel.Session) error
}
type Target struct {
	Kind      string
	Provider  string
	SessionID string
}
type Request struct {
	Target                          Target
	Focus, Title, Brief             *string
	IncludeGit, Fast, ArchiveSource *bool
}
type BriefRequest struct {
	Focus            *string
	IncludeGit, Fast *bool
}
type BriefResponse struct {
	Brief      string `json:"brief"`
	Fallback   bool   `json:"fallback"`
	HadContext bool   `json:"had_context"`
}
type Delivery struct {
	ID            string          `json:"id"`
	SourceID      string          `json:"source_id"`
	State         string          `json:"state"`
	Brief         string          `json:"brief"`
	Focus         string          `json:"focus"`
	ArchiveSource bool            `json:"archive_source"`
	IncludeGit    bool            `json:"include_git"`
	Fast          bool            `json:"fast"`
	Error         *string         `json:"error"`
	UpdatedAt     chronotime.Time `json:"updated_at"`
}
type Options struct {
	Lifecycle context.Context
	Manager   Manager
	Authority Authority
	Create    func(context.Context, identity.User, sessionmodel.Session, string, string) (sessionmodel.Session, error)
	Gather    func(context.Context, sessionmodel.Session) (string, error)
	Git       func(context.Context, sessionmodel.Session) (string, error)
	Summarize func(context.Context, string, string, *string, time.Duration) (string, error)
	WaitReady func(context.Context, string) error
	Notice    func(string, string, string)
}
type Service struct {
	options Options
	ctx     context.Context
	cancel  context.CancelFunc
	mu      sync.Mutex
	closed  bool
	claims  map[string]bool
	work    sync.WaitGroup
	once    sync.Once
}

func New(o Options) (*Service, error) {
	if o.Lifecycle == nil || o.Manager == nil || o.Authority == nil || o.Create == nil || o.Gather == nil || o.Git == nil || o.Summarize == nil || o.WaitReady == nil || o.Notice == nil {
		return nil, errors.New("handover requires actual session, authority, context, summarizer, readiness and lifetime hosts")
	}
	if e := o.Lifecycle.Err(); e != nil {
		return nil, e
	}
	ctx, cancel := context.WithCancel(o.Lifecycle)
	return &Service{options: o, ctx: ctx, cancel: cancel, claims: map[string]bool{}}, nil
}
func invalid(s string) error  { return core.Error{Kind: core.Invalid, Detail: s} }
func conflict(s string) error { return core.Error{Kind: core.Conflict, Detail: s} }
func (s *Service) Admit(parent context.Context) (context.Context, func(), error) {
	s.mu.Lock()
	if s.closed || s.ctx.Err() != nil {
		s.mu.Unlock()
		return nil, nil, core.Error{Kind: core.Upstream, Detail: "handover service is shutting down"}
	}
	s.work.Add(1)
	s.mu.Unlock()
	ctx, cancel := context.WithCancel(parent)
	callback := make(chan struct{})
	stop := context.AfterFunc(s.ctx, func() { defer close(callback); cancel() })
	var once sync.Once
	return ctx, func() {
		once.Do(func() {
			if !stop() {
				<-callback
			}
			cancel()
			s.work.Done()
		})
	}, nil
}
func (s *Service) Close() {
	if s == nil {
		return
	}
	s.once.Do(func() { s.mu.Lock(); s.closed = true; s.cancel(); s.mu.Unlock(); s.work.Wait() })
}
func (s *Service) claim(id string) (func(), error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.ctx.Err() != nil {
		return nil, core.Error{Kind: core.Upstream, Detail: "handover service is shutting down"}
	}
	if s.claims[id] {
		return nil, conflict("a handover operation is already active for this target")
	}
	s.claims[id] = true
	var once sync.Once
	return func() { once.Do(func() { s.mu.Lock(); delete(s.claims, id); s.mu.Unlock() }) }, nil
}
func requireAgent(row sessionmodel.Session) error {
	if row.Kind != sessionmodel.Agent || row.Provider == "shell" {
		return invalid("handover requires a reasoning agent session; plain shells are not supported")
	}
	return nil
}
func (s *Service) source(ctx context.Context, u identity.User, id string) (sessionmodel.Session, error) {
	row, e := s.options.Manager.Get(ctx, id)
	if e != nil {
		return row, e
	}
	if e = requireAgent(row); e != nil {
		return row, e
	}
	if e = s.options.Authority.Editor(ctx, u, row.WorkspaceID); e != nil {
		return row, e
	}
	return row, s.options.Authority.Owner(ctx, u, row)
}
func value(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
func flag(p *bool, def bool) bool {
	if p == nil {
		return def
	}
	return *p
}
func (s *Service) save(ctx context.Context, id string, d *Delivery, state string, failure *string) (sessionmodel.Session, error) {
	d.State = state
	d.Error = failure
	d.UpdatedAt = chronotime.Now()
	p, e := orderedjson.Marshal(struct {
		From     string    `json:"handover_from"`
		Pending  bool      `json:"handover_pending"`
		Delivery *Delivery `json:"handover"`
	}{d.SourceID, state == "preparing" || state == "awaiting_target", d})
	if e != nil {
		return sessionmodel.Session{}, e
	}
	return s.options.Manager.UpdateMeta(ctx, id, p)
}
func (s *Service) Begin(parent context.Context, u identity.User, id string, r Request) (sessionmodel.Session, error) {
	ctx, done, e := s.Admit(parent)
	if e != nil {
		return sessionmodel.Session{}, e
	}
	defer done()
	return s.begin(ctx, u, id, r, nil)
}
func (s *Service) begin(ctx context.Context, u identity.User, id string, r Request, expected *string) (sessionmodel.Session, error) {
	source, e := s.source(ctx, u, id)
	if e != nil {
		return sessionmodel.Session{}, e
	}
	var target sessionmodel.Session
	switch r.Target.Kind {
	case "new_agent":
		provider := strings.TrimSpace(r.Target.Provider)
		if provider == "" || provider == "shell" {
			return target, invalid("choose a reasoning agent provider; plain shells cannot receive handovers")
		}
		title := strings.TrimSpace(value(r.Title))
		if title == "" {
			title = "Handover from " + source.Provider
		}
		target, e = s.options.Create(ctx, u, source, provider, title)
	case "existing_session":
		target, e = s.options.Manager.Get(ctx, r.Target.SessionID)
		if e != nil {
			return target, e
		}
		if e = requireAgent(target); e != nil {
			return target, e
		}
		if target.ID == source.ID {
			return target, invalid("cannot hand a session over to itself")
		}
		if target.WorkspaceID != source.WorkspaceID {
			return target, invalid("target session is in a different workspace")
		}
		e = s.options.Authority.Owner(ctx, u, target)
	default:
		return target, invalid("unknown handover target")
	}
	if e != nil {
		return target, e
	}
	release, e := s.claim(target.ID)
	if e != nil {
		return target, e
	}
	owned := false
	defer func() {
		if !owned {
			release()
		}
	}()
	if expected != nil {
		current, e := s.options.Manager.Get(ctx, target.ID)
		if e != nil {
			return target, e
		}
		d, e := parseDelivery(current, "no saved handover to retry")
		if e != nil || d.ID != *expected {
			return target, conflict("handover changed; refresh before retrying")
		}
		if !retryable(d.State) {
			return target, conflict("this handover has already been sent; confirm receipt instead")
		}
	}
	brief := value(r.Brief)
	if strings.TrimSpace(brief) == "" {
		brief = ""
	}
	d := Delivery{ID: core.NewID(), SourceID: source.ID, State: "preparing", Brief: brief, Focus: value(r.Focus), ArchiveSource: flag(r.ArchiveSource, false), IncludeGit: flag(r.IncludeGit, true), Fast: flag(r.Fast, false)}
	target, e = s.save(ctx, target.ID, &d, "preparing", nil)
	if e != nil {
		return target, e
	}
	s.mu.Lock()
	if s.closed || s.ctx.Err() != nil {
		s.mu.Unlock()
		return target, core.Error{Kind: core.Upstream, Detail: "handover service is shutting down"}
	}
	s.work.Add(1)
	owned = true
	s.mu.Unlock()
	go func() {
		defer s.work.Done()
		defer release()
		// Tokio isolates a spawned task panic and still drops its claim. Keep
		// that boundary without logging transcript/brief or inventing receipt.
		defer func() {
			if recover() != nil {
				slog.Error("handover worker interrupted; delivery retained for retry", "target", target.ID)
			}
		}()
		s.deliver(source, target, d, brief)
	}()
	return target, nil
}
func (s *Service) deliver(source, target sessionmodel.Session, d Delivery, brief string) {
	ctx := s.ctx
	if brief != "" {
		brief = strings.TrimSpace(brief)
	} else {
		brief = s.generate(ctx, source, d.Focus, d.IncludeGit, d.Fast).Brief
	}
	if ctx.Err() != nil {
		return
	}
	d.Brief = brief
	if _, e := s.save(ctx, target.ID, &d, "awaiting_target", nil); e != nil {
		return
	}
	_ = s.options.WaitReady(ctx, target.ID)
	if ctx.Err() != nil {
		return
	}
	prompt := handovertext.ComposePrompt(source.Provider, brief, d.Focus)
	if e := s.options.Manager.SubmitText(ctx, target.ID, prompt); e != nil {
		if ctx.Err() != nil {
			return
		}
		failure := "Could not submit the brief. Inspect the target before retrying."
		_, _ = s.save(ctx, target.ID, &d, "failed", &failure)
		s.options.Notice("error", "Handover failed", "Could not deliver the brief to "+target.Title+".")
		return
	}
	_, _ = s.save(ctx, target.ID, &d, "sent", nil)
	s.options.Notice("info", "Handover sent", "Brief sent to "+target.Title+". Confirm receipt in the target's handover panel.")
}
func (s *Service) generate(ctx context.Context, source sessionmodel.Session, focus string, git, fast bool) BriefResponse {
	parts := []string{}
	if v, e := s.options.Gather(ctx, source); e == nil && strings.TrimSpace(v) != "" {
		parts = append(parts, v)
	}
	if git {
		if v, e := s.options.Git(ctx, source); e == nil && v != "" {
			parts = append(parts, "=== GIT STATE ===\n"+v)
		}
	}
	if len(parts) == 0 {
		return BriefResponse{}
	}
	joined := strings.Join(parts, "\n\n")
	var model *string
	if fast {
		x := "haiku"
		model = &x
	}
	text, e := s.options.Summarize(ctx, handovertext.SummaryPrompt(joined, focus), source.CWD, model, 120*time.Second)
	if e == nil && strings.TrimSpace(text) != "" {
		return BriefResponse{Brief: strings.TrimSpace(text), HadContext: true}
	}
	return BriefResponse{Brief: handovertext.FallbackBrief(joined), Fallback: true, HadContext: true}
}
func (s *Service) Brief(parent context.Context, u identity.User, id string, r BriefRequest) (BriefResponse, error) {
	ctx, done, e := s.Admit(parent)
	if e != nil {
		return BriefResponse{}, e
	}
	defer done()
	source, e := s.source(ctx, u, id)
	if e != nil {
		return BriefResponse{}, e
	}
	out := s.generate(ctx, source, value(r.Focus), flag(r.IncludeGit, true), flag(r.Fast, false))
	if e = ctx.Err(); e != nil {
		return BriefResponse{}, e
	}
	return out, nil
}
func parseDelivery(target sessionmodel.Session, message string) (Delivery, error) {
	var meta map[string]json.RawMessage
	var d Delivery
	if _, e := serdejson.ParseValue(target.Meta); e != nil {
		return d, invalid(message)
	}
	if json.Unmarshal(target.Meta, &meta) != nil {
		return d, invalid(message)
	}
	fields := []serdejson.Field{}
	for _, name := range []string{"id", "source_id", "state", "brief", "focus"} {
		fields = append(fields, serdejson.Field{Name: name, Kind: serdejson.String, Required: true})
	}
	for _, name := range []string{"archive_source", "include_git", "fast"} {
		fields = append(fields, serdejson.Field{Name: name, Kind: serdejson.Bool, Required: true})
	}
	fields = append(fields, serdejson.Field{Name: "error", Kind: serdejson.String, Nullable: true}, serdejson.Field{Name: "updated_at", Kind: serdejson.String, Required: true, Validate: func(b json.RawMessage) error { var t chronotime.Time; return json.Unmarshal(b, &t) }})
	known, e := serdejson.ParseContent(meta["handover"], serdejson.Schema{Name: "Delivery", Fields: fields})
	if e != nil {
		return d, invalid(message)
	}
	canonical, marshalErr := json.Marshal(known)
	if marshalErr != nil || json.Unmarshal(canonical, &d) != nil {
		return d, invalid(message)
	}
	return d, nil
}
func retryable(state string) bool {
	return state == "failed" || state == "preparing" || state == "awaiting_target"
}
func (s *Service) Retry(parent context.Context, u identity.User, id, deliveryID string) (sessionmodel.Session, error) {
	ctx, done, e := s.Admit(parent)
	if e != nil {
		return sessionmodel.Session{}, e
	}
	defer done()
	target, e := s.options.Manager.Get(ctx, id)
	if e != nil {
		return target, e
	}
	if e = s.options.Authority.Editor(ctx, u, target.WorkspaceID); e != nil {
		return target, e
	}
	if e = s.options.Authority.Owner(ctx, u, target); e != nil {
		return target, e
	}
	d, e := parseDelivery(target, "no saved handover to retry")
	if e != nil {
		return target, e
	}
	if d.ID != deliveryID {
		return target, conflict("handover changed; refresh before retrying")
	}
	if !retryable(d.State) {
		return target, conflict("this handover has already been sent; confirm receipt instead")
	}
	return s.begin(ctx, u, d.SourceID, Request{Target: Target{Kind: "existing_session", SessionID: id}, Focus: &d.Focus, Brief: &d.Brief, IncludeGit: &d.IncludeGit, Fast: &d.Fast, ArchiveSource: &d.ArchiveSource}, &deliveryID)
}
func (s *Service) Acknowledge(parent context.Context, u identity.User, id, deliveryID string) (sessionmodel.Session, error) {
	ctx, done, e := s.Admit(parent)
	if e != nil {
		return sessionmodel.Session{}, e
	}
	defer done()
	release, e := s.claim(id)
	if e != nil {
		return sessionmodel.Session{}, e
	}
	defer release()
	target, e := s.options.Manager.Get(ctx, id)
	if e != nil {
		return target, e
	}
	if e = s.options.Authority.Editor(ctx, u, target.WorkspaceID); e != nil {
		return target, e
	}
	if e = s.options.Authority.Owner(ctx, u, target); e != nil {
		return target, e
	}
	d, e := parseDelivery(target, "no saved handover to acknowledge")
	if e != nil {
		return target, e
	}
	if d.ID != deliveryID {
		return target, conflict("handover changed; refresh before acknowledging")
	}
	if d.State == "acknowledged" {
		return target, nil
	}
	if d.State != "sent" {
		return target, conflict("only a sent handover can be acknowledged")
	}
	if d.ArchiveSource {
		source, e := s.options.Manager.Get(ctx, d.SourceID)
		if e != nil {
			return target, e
		}
		if e = s.options.Authority.Owner(ctx, u, source); e != nil {
			return target, e
		}
		if source.WorkspaceID != target.WorkspaceID {
			return target, invalid("handover source workspace changed")
		}
		if _, e = s.options.Manager.Archive(ctx, source.ID); e != nil {
			return target, e
		}
	}
	return s.save(ctx, id, &d, "acknowledged", nil)
}
