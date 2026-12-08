package channels

import (
	"context"
	"errors"
	"log/slog"
	"reflect"
	"sync"
	"time"

	"otto/internal/channelmodel"
	"otto/internal/channelsrepo"
	"otto/internal/secrets"
	"otto/internal/state"
)

type ChannelSupervisorOptions struct {
	Transports  *Transports
	Store       *state.Store
	Secrets     secrets.SecretStore
	Sink        PreparedInboundSink
	Admission   *InboundAdmission
	Health      *ListenerHealth
	Telegram    TelegramReceiveOptions
	Slack       SlackReceiveOptions
	Logger      *slog.Logger
	rescanEvery time.Duration // private fixture clock profile; production15s
}
type ChannelSupervisor struct {
	o      ChannelSupervisorOptions
	repo   *channelsrepo.IntegrationsRepo
	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}
	once   sync.Once
}

// NewChannelSupervisor starts only actual configured receive clients. It owns
// listener generations, borrows the shared store/secret authority/bridge and
// does not create a second session or credential service.
func NewChannelSupervisor(parent context.Context, o ChannelSupervisorOptions) (*ChannelSupervisor, error) {
	if parent == nil || o.Store == nil || o.Store.Reader == nil || o.Store.Writer == nil || nilReceiveDependency(o.Secrets) || nilReceiveDependency(o.Sink) || o.Admission == nil {
		return nil, errors.New("channel supervisor requires lifetime, actual state, shared secrets, prepared bridge and shared admission")
	}
	if o.Transports != nil && !o.Transports.Ready() {
		return nil, errors.New("channel supervisor requires initialized shared transports")
	}
	if err := parent.Err(); err != nil {
		return nil, err
	}
	if o.Health == nil {
		o.Health = DefaultListenerHealth()
	}
	if o.rescanEvery <= 0 {
		o.rescanEvery = channelRescanInterval
	}
	ctx, cancel := context.WithCancel(parent)
	s := &ChannelSupervisor{o: o, repo: channelsrepo.NewIntegrationsRepo(o.Store), ctx: ctx, cancel: cancel, done: make(chan struct{})}
	go s.run()
	return s, nil
}
func (s *ChannelSupervisor) UsesStore(store *state.Store) bool { return s != nil && s.o.Store == store }

// Close cancels and joins receive requests/notices; admitted bridge work belongs
// to the borrowed sink and is joined by its owner afterwards. Shared secrets
// and state remain usable until the daemon closes them in dependency order.
func (s *ChannelSupervisor) Close() {
	if s == nil {
		return
	}
	s.once.Do(func() { s.cancel(); <-s.done })
}

// receiveGeneration retains cancellation until all consumers have retired.
// The supervisor alone adds listeners and retires generations; a replacement
// is never published before the previous generation has cancelled and joined.
type receiveGeneration struct {
	ctx       context.Context
	cancel    context.CancelFunc
	listeners sync.WaitGroup
}

func newReceiveGeneration(parent context.Context) *receiveGeneration {
	ctx, cancel := context.WithCancel(parent)
	return &receiveGeneration{ctx: ctx, cancel: cancel}
}
func (g *receiveGeneration) retire() {
	if g != nil {
		g.cancel()
		g.listeners.Wait()
	}
}

func (s *ChannelSupervisor) run() {
	defer close(s.done)
	var generation *receiveGeneration
	var last []listenerSignature
	hasSignature := false
	var pending []channelmodel.Integration
	listening := map[string]bool{}
	var liveKeys []listenerKey
	stopGeneration := func() {
		generation.retire()
		generation = nil
	}
	defer stopGeneration()
	timer := time.NewTicker(s.o.rescanEvery)
	defer timer.Stop()
	for {
		if s.ctx.Err() != nil {
			return
		}
		integrations, err := s.repo.ListAllEnabled(s.ctx)
		if err == nil {
			signature := generationSignature(integrations)
			if !hasSignature || !reflect.DeepEqual(last, signature) {
				stopGeneration()
				generation = newReceiveGeneration(s.ctx)
				listening = map[string]bool{}
				keys := listenerKeys(integrations)
				desired := map[listenerKey]bool{}
				for _, key := range keys {
					desired[key] = true
				}
				for _, key := range liveKeys {
					if !desired[key] {
						s.o.Health.Remove(key.workspace, key.channel)
					}
				}
				liveKeys = keys
				pending = s.startListeners(generation.ctx, integrations, listening, &generation.listeners)
				last = signature
				hasSignature = true
			} else if len(pending) > 0 {
				pending = s.startListeners(generation.ctx, pending, listening, &generation.listeners)
			}
		} else if s.ctx.Err() == nil && s.o.Logger != nil {
			s.o.Logger.Warn("channel manager: failed to load integrations; retaining current listeners", "error", err)
		}
		select {
		case <-s.ctx.Done():
			return
		case <-timer.C:
		}
	}
}
func (s *ChannelSupervisor) startListeners(ctx context.Context, integrations []channelmodel.Integration, listening map[string]bool, generation *sync.WaitGroup) []channelmodel.Integration {
	// Serial secret resolution is the source's one blocking batch, performed on
	// this owned Go supervisor goroutine, never on the HTTP or socket read loop.
	waiting := []channelmodel.Integration{}
	type resolvedTokens struct {
		tokens listenerTokens
		err    error
	}
	resolved := make([]resolvedTokens, len(integrations))
	for index, integration := range integrations {
		resolved[index].tokens, resolved[index].err = resolveListenerTokens(s.o.Secrets, integration)
	}
	for index, integration := range integrations {
		if ctx.Err() != nil {
			return waiting
		}
		tokens, err := resolved[index].tokens, resolved[index].err
		if err != nil {
			s.o.Health.WaitingForToken(integration.WorkspaceID, integration.Channel, err.Error())
			waiting = append(waiting, integration)
			continue
		}
		if tokens.Channel == "" {
			continue
		}
		if OpenToEveryone(integration) && s.o.Logger != nil {
			s.o.Logger.Warn("channel OPEN TO EVERYONE: blank allowed_users with open_to_all — any sender can drive an agent session; set an allow-list in Settings → Channels", "workspace", integration.WorkspaceID, "channel", integration.Channel)
		}
		identity := tokens.Bot
		conflict := "This bot token is already polled by another enabled workspace — disable one of them."
		if tokens.Channel == channelmodel.Slack {
			identity = tokens.App
			conflict = "This Slack app token is already connected for another enabled workspace — Slack would split messages between them. Disable one of them."
		}
		if listening[identity] {
			s.o.Health.Conflict(integration.WorkspaceID, integration.Channel, conflict)
			continue
		}
		listening[identity] = true
		health := s.o.Health.Begin(integration.WorkspaceID, integration.Channel)
		generation.Add(1)
		go func(i channelmodel.Integration, t listenerTokens, h Health) {
			defer generation.Done()
			if t.Channel == channelmodel.Telegram {
				o := s.telegramReceiveOptions(t.Bot, h)
				_ = RunTelegram(ctx, i, t.Bot, s.o.Sink, o)
			} else {
				o := s.slackReceiveOptions(t.Bot, h)
				_ = RunSlack(ctx, i, t.Bot, t.App, s.o.Sink, o)
			}
		}(integration, tokens, health)
	}
	return waiting
}
