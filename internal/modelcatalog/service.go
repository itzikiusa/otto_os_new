package modelcatalog

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"otto/internal/chronotime"
	"otto/internal/orderedjson"
	"otto/internal/state"
	"strings"
	"sync"
	"time"
)

const FetchTimeout = 15 * time.Second
const RefreshEvery = time.Hour

var knownProviders = []string{"claude", "codex", "agy"}

type Options struct {
	Environment []string
	FetchText   func(context.Context, string) (string, error)
	Probe       func(context.Context) ([]Pair, error)
	Now         func() chronotime.Time
	Wait        func(context.Context, time.Duration) bool
}
type CatalogModel struct {
	ID     string `json:"id"`
	Label  string `json:"label"`
	Source string `json:"source"`
}
type ProviderCatalog struct {
	Models    []CatalogModel `json:"models"`
	FetchedAt *string        `json:"fetched_at"`
	Stale     bool           `json:"stale"`
	LastError *string        `json:"last_error,omitempty"`
}
type Response struct {
	Providers map[string]ProviderCatalog `json:"providers"`
}
type Service struct {
	repo            *Repository
	options         Options
	ctx             context.Context
	cancel          context.CancelFunc
	mu              sync.Mutex
	status          map[string]string
	closed, started bool
	work            sync.WaitGroup
	once            sync.Once
}

func New(ctx context.Context, store *state.Store, o Options) (*Service, error) {
	if ctx == nil || store == nil || store.Reader == nil || store.Writer == nil {
		return nil, errors.New("model catalog requires actual state and lifetime")
	}
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	if o.Environment == nil {
		o.Environment = os.Environ()
	}
	o.Environment = append([]string{}, o.Environment...)
	if o.Now == nil {
		o.Now = chronotime.Now
	}
	if o.Wait == nil {
		o.Wait = wait
	}
	if o.FetchText == nil {
		o.FetchText = fetchText
	}
	if o.Probe == nil {
		env := o.Environment
		o.Probe = func(ctx context.Context) ([]Pair, error) { return probeAGY(ctx, env) }
	}
	life, cancel := context.WithCancel(ctx)
	return &Service{repo: NewRepository(store), options: o, ctx: life, cancel: cancel, status: map[string]string{}}, nil
}
func (s *Service) UsesStore(store *state.Store) bool { return s != nil && s.repo.UsesStore(store) }
func (s *Service) admit(ctx context.Context) (context.Context, func(), error) {
	if ctx == nil {
		return nil, nil, errors.New("model catalog requires request lifetime")
	}
	if e := ctx.Err(); e != nil {
		return nil, nil, e
	}
	s.mu.Lock()
	if s.closed || s.ctx.Err() != nil {
		s.mu.Unlock()
		return nil, nil, errors.New("model catalog shutting down")
	}
	s.work.Add(1)
	s.mu.Unlock()
	own, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	stop := context.AfterFunc(s.ctx, func() { defer close(done); cancel() })
	return own, func() {
		if !stop() {
			<-done
		}
		cancel()
		s.work.Done()
	}, nil
}
func (s *Service) Close() {
	if s != nil {
		s.once.Do(func() { s.mu.Lock(); s.closed = true; s.cancel(); s.mu.Unlock(); s.work.Wait() })
	}
}
func wait(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return ctx.Err() == nil
	}
}
func (s *Service) Start(ctx context.Context) error {
	if ctx == nil {
		return errors.New("model catalog startup requires lifetime")
	}
	if e := ctx.Err(); e != nil {
		return e
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.ctx.Err() != nil {
		return errors.New("model catalog shutting down")
	}
	if s.started {
		return nil
	}
	s.started = true
	s.work.Add(1)
	go func() {
		defer s.work.Done()
		if !s.options.Wait(s.ctx, 10*time.Second) {
			return
		}
		for s.ctx.Err() == nil {
			s.refreshAll(s.ctx)
			if !s.options.Wait(s.ctx, RefreshEvery) {
				return
			}
		}
	}()
	return nil
}
func (s *Service) setStatus(p string, e error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e == nil {
		delete(s.status, p)
	} else {
		s.status[p] = e.Error()
	}
}
func (s *Service) payload(ctx context.Context) (Response, error) {
	rows, e := s.repo.ListAll(ctx)
	if e != nil {
		return Response{}, e
	}
	s.mu.Lock()
	status := map[string]string{}
	for p, e := range s.status {
		status[p] = e
	}
	s.mu.Unlock()
	out := Response{Providers: map[string]ProviderCatalog{}}
	empty := func(p string) ProviderCatalog {
		v := ProviderCatalog{Models: []CatalogModel{}, Stale: true}
		if e, ok := status[p]; ok {
			v.LastError = &e
		}
		return v
	}
	for _, p := range knownProviders {
		out.Providers[p] = empty(p)
	}
	for _, row := range rows {
		cat, ok := out.Providers[row.Provider]
		if !ok {
			cat = empty(row.Provider)
		}
		if row.Source != "manual" && (cat.FetchedAt == nil || row.FetchedAt > *cat.FetchedAt) {
			at := row.FetchedAt
			cat.FetchedAt = &at
		}
		cat.Models = append(cat.Models, CatalogModel{row.ModelID, row.Label, row.Source})
		out.Providers[row.Provider] = cat
	}
	for p, cat := range out.Providers {
		if cat.FetchedAt != nil {
			if at, e := chronotime.ParseRFC3339(*cat.FetchedAt); e == nil {
				age := s.options.Now().Sub(at)
				cat.Stale = age.NumSeconds() > 86400 || age.NumSeconds() == 86400 && age.SubsecNanos() > 0
			}
		}
		out.Providers[p] = cat
	}
	return out, nil
}
func (s *Service) Payload(ctx context.Context) (Response, error) {
	ctx, release, e := s.admit(ctx)
	if e != nil {
		return Response{}, e
	}
	defer release()
	return s.payload(ctx)
}
func (s *Service) Refresh(ctx context.Context, provider *string) (Response, error) {
	ctx, release, e := s.admit(ctx)
	if e != nil {
		return Response{}, e
	}
	defer release()
	p := ""
	if provider != nil {
		p = strings.TrimSpace(*provider)
	}
	if p == "" {
		s.refreshAll(ctx)
	} else {
		s.refreshProvider(ctx, p)
	}
	if e = ctx.Err(); e != nil {
		return Response{}, e
	}
	return s.payload(ctx)
}
func (s *Service) refreshAll(ctx context.Context) {
	for _, p := range knownProviders {
		if ctx.Err() != nil {
			return
		}
		s.refreshProvider(ctx, p)
	}
}
func (s *Service) fetch(ctx context.Context, url string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, FetchTimeout)
	defer cancel()
	return s.options.FetchText(ctx, url)
}
func (s *Service) refreshProvider(ctx context.Context, p string) {
	errs := []string{}
	for _, source := range []string{"cli", "scrape", "catalog"} {
		if ctx.Err() != nil {
			return
		}
		var models []Pair
		var e error
		switch source {
		case "cli":
			if p != "agy" {
				continue
			}
			probeCtx, cancel := context.WithTimeout(ctx, FetchTimeout)
			models, e = s.options.Probe(probeCtx)
			if errors.Is(probeCtx.Err(), context.DeadlineExceeded) {
				e = errors.New("agy models: timed out")
			}
			cancel()
			if e == nil && len(models) == 0 {
				e = errors.New("agy models: no ids in output")
			}
		case "scrape":
			url := ""
			var extract func(string) []string
			switch p {
			case "claude":
				url, extract = "https://platform.claude.com/docs/en/models/overview", ExtractClaudeIDs
			case "codex":
				url, extract = "https://learn.chatgpt.com/docs/models", ExtractCodexIDs
			case "agy":
				url, extract = "https://ai.google.dev/gemini-api/docs/models", ExtractGeminiIDs
			default:
				continue
			}
			var html string
			html, e = s.fetch(ctx, url)
			if e == nil {
				ids := extract(html)
				for _, id := range ids {
					models = append(models, Pair{id, id})
				}
				if len(models) == 0 {
					e = fmt.Errorf("%s: no model ids extracted", url)
				}
			}
		default:
			var body string
			body, e = s.fetch(ctx, "https://models.dev/api.json")
			if e == nil {
				var v any
				v, e = orderedjson.Decode([]byte(body))
				if e != nil {
					e = fmt.Errorf("models.dev: %w", e)
				} else {
					models = ParseModelsDev(v, p)
					if len(models) == 0 {
						e = fmt.Errorf("models.dev: no '%s' family models", p)
					}
				}
			}
		}
		if e != nil {
			errs = append(errs, source+": "+e.Error())
			continue
		}
		if e = s.repo.UpsertBatch(ctx, p, source, models); e != nil {
			slog.WarnContext(ctx, "model catalog persist failed", "provider", p, "error", e)
			s.setStatus(p, fmt.Errorf("persist: %w", e))
		} else {
			slog.DebugContext(ctx, "model catalog refreshed", "provider", p, "source", source, "count", len(models))
			s.setStatus(p, nil)
		}
		return
	}
	joined := strings.Join(errs, "; ")
	slog.WarnContext(ctx, "model catalog refresh failed (keeping last good list)", "provider", p, "error", joined)
	s.setStatus(p, errors.New(joined))
}
