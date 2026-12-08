package telemetrycollector

import (
	"context"
	"errors"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"otto/internal/hostreceipt"
	"otto/internal/processidentity"
)

type desktopOwner interface {
	Identity(context.Context, *processidentity.Inspector) (processidentity.Basic, error)
	Done() <-chan struct{}
}

// scopedDesktopOwner extends only kernel-peer registrations. Existing native
// receipts retain their original interface and discovery behavior.
type scopedDesktopOwner interface {
	desktopOwner
	sampleLease(context.Context, *processidentity.Inspector) (context.Context, func(), error)
	stop()
	join(context.Context) error
	shutdownComplete() bool
}

type desktopProcessReader interface {
	InspectBasic(context.Context, processidentity.PID) (*processidentity.Basic, error)
	ListBasic(context.Context) ([]processidentity.Basic, error)
}

// DesktopRegistration borrows an opaque native receipt or kernel peer and the Service's
// exact Inspector. Close revokes publication first and joins admitted samples;
// a deadline retains its reachable join owner. It owns no external process.
type DesktopRegistration struct {
	service     *Service
	inspector   *processidentity.Inspector
	owner       desktopOwner
	identity    processidentity.Basic
	reader      desktopProcessReader
	raw         rawResources
	now         func() time.Time
	mu          sync.Mutex
	closed      bool
	active      sync.WaitGroup
	done        chan struct{}
	scope       context.Context
	cancelScope context.CancelFunc
	cacheMu     sync.Mutex
	discovered  time.Time
	cached      []resourceTarget
}

func newDesktopRegistration(s *Service, inspector *processidentity.Inspector, owner desktopOwner, id processidentity.Basic, reader desktopProcessReader, raw rawResources) *DesktopRegistration {
	r := &DesktopRegistration{service: s, inspector: inspector, owner: owner, identity: cloneDesktopIdentity(id), reader: reader, raw: raw, now: time.Now}
	if _, ok := owner.(scopedDesktopOwner); ok {
		r.scope, r.cancelScope = context.WithCancel(context.Background())
	}
	return r
}
func cloneDesktopIdentity(id processidentity.Basic) processidentity.Basic {
	if id.RealUID != nil {
		v := *id.RealUID
		id.RealUID = &v
	}
	if id.Executable != nil {
		v := *id.Executable
		id.Executable = &v
	}
	return id
}
func sameDesktopIdentity(a, b processidentity.Basic) bool {
	return a.PID != 0 && a.PID == b.PID && a.Birth == b.Birth && !a.Zombie && !b.Zombie && a.RealUID != nil && b.RealUID != nil && *a.RealUID == *b.RealUID && a.Executable != nil && b.Executable != nil && *a.Executable == *b.Executable
}
func (r *DesktopRegistration) valid() bool {
	if r == nil {
		return false
	}
	r.mu.Lock()
	closed := r.closed
	r.mu.Unlock()
	if closed {
		return false
	}
	select {
	case <-r.owner.Done():
		return false
	default:
		return true
	}
}
func (r *DesktopRegistration) begin() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return false
	}
	select {
	case <-r.owner.Done():
		return false
	default:
	}
	r.active.Add(1)
	return true
}
func (r *DesktopRegistration) Close(ctx context.Context) error {
	if r == nil {
		return nil
	}
	if ctx == nil {
		return errors.New("nil desktop registration close context")
	}
	scoped, ok := r.owner.(scopedDesktopOwner)
	if ok {
		scoped.stop()
	}
	if err := r.closeRegistration(ctx); err != nil {
		return err
	}
	if ok {
		return scoped.join(ctx)
	}
	return nil
}
func (r *DesktopRegistration) closeRegistration(ctx context.Context) error {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	if !r.closed {
		r.closed = true
		if r.cancelScope != nil {
			r.cancelScope()
		}
		r.done = make(chan struct{})
		go func() { r.active.Wait(); close(r.done) }()
	}
	done := r.done
	r.mu.Unlock()
	if r.service != nil {
		r.service.mu.Lock()
		if r.service.desktop == r {
			r.service.desktop = nil
		}
		r.service.mu.Unlock()
	}
	select {
	case <-done:
		return nil
	default:
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (s *Service) RegisterDesktopHost(ctx context.Context, receipt *hostreceipt.Receipt) (*DesktopRegistration, error) {
	if receipt == nil {
		return nil, errors.New("desktop telemetry requires an actual native receipt")
	}
	s.mu.Lock()
	sampler := s.sampler
	closed := s.closed
	mode := s.hostMode
	s.mu.Unlock()
	if mode != HostModeNativePending {
		return nil, errors.New("desktop telemetry registration requires native-pending host mode")
	}
	if closed || sampler == nil {
		return nil, errors.New("desktop telemetry requires a live managed sampler")
	}
	inspector, ok := sampler.identity.(*processidentity.Inspector)
	if !ok {
		return nil, errors.New("desktop telemetry requires its actual shared inspector")
	}
	id, err := receipt.Identity(ctx, inspector)
	if err != nil {
		return nil, err
	}
	if _, present, err := sampler.raw.ResourceCoalition(ctx, id); err != nil || !present {
		if err != nil {
			return nil, err
		}
		return nil, errors.New("native desktop resource coalition is unavailable")
	}
	r := newDesktopRegistration(s, inspector, receipt, id, inspector, sampler.raw)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.sampler != sampler || s.desktop != nil {
		return nil, errors.New("desktop telemetry registration changed or already exists")
	}
	s.desktop = r
	return r, nil
}
func desktopLabel(id processidentity.Basic, host processidentity.Basic) string {
	if id.PID == host.PID || id.Zombie || id.RealUID == nil || host.RealUID == nil || *id.RealUID != *host.RealUID || id.Executable == nil {
		return ""
	}
	path := *id.Executable
	if filepath.Clean(path) != path {
		return ""
	}
	path = desktopSourceExecutable(path, desktopWebKitRoot)
	if !strings.HasPrefix(path, desktopWebKitRoot+"/") {
		return ""
	}
	switch filepath.Base(path) {
	case "com.apple.WebKit.WebContent", "com.apple.WebKit.WebContent.EnhancedSecurity":
		return "ui-webcontent"
	case "com.apple.WebKit.GPU":
		return "ui-gpu"
	case "com.apple.WebKit.Networking":
		return "ui-network"
	}
	return ""
}
func (r *DesktopRegistration) discover(ctx context.Context) ([]resourceTarget, error) {
	if !r.valid() {
		return nil, errors.New("native desktop receipt is revoked")
	}
	id, err := r.owner.Identity(ctx, r.inspector)
	if err != nil {
		return nil, err
	}
	if !sameDesktopIdentity(id, r.identity) {
		return nil, processidentity.ErrChanged
	}
	cohort, present, err := r.raw.ResourceCoalition(ctx, id)
	if err != nil {
		return nil, err
	}
	if !present {
		return nil, errors.New("native desktop resource coalition is unavailable")
	}
	r.cacheMu.Lock()
	defer r.cacheMu.Unlock()
	now := r.now()
	if r.discovered.IsZero() || now.Sub(r.discovered) >= 30*time.Second {
		all, e := r.reader.ListBasic(ctx)
		if e != nil {
			return nil, e
		}
		sort.Slice(all, func(i, j int) bool { return all[i].PID < all[j].PID })
		r.cached = nil
		for _, candidate := range all {
			label := desktopLabel(candidate, id)
			if label == "" {
				continue
			}
			c, ok, e := r.raw.ResourceCoalition(ctx, candidate)
			if e != nil {
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				continue
			}
			if !ok || c != cohort {
				continue
			}
			r.cached = append(r.cached, resourceTarget{label, cloneDesktopIdentity(candidate)})
			// Source caps desktop-related identities at16. Its desktop incarnation
			// is already the shared daemon target, leaving at most15 child targets.
			if len(r.cached) >= 15 {
				break
			}
		}
		r.discovered = now
	}
	out := []resourceTarget{}
	// An installed peer is a distinct desktop process; an in-process native
	// receipt shares the daemon target. Keep source16 total (host+15 children).
	if _, ok := r.owner.(scopedDesktopOwner); ok {
		out = append(out, resourceTarget{"desktop", cloneDesktopIdentity(id)})
	}
	for _, candidate := range r.cached {
		current, e := r.reader.InspectBasic(ctx, candidate.identity.PID)
		if e != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			continue
		}
		if current == nil || !sameDesktopIdentity(*current, candidate.identity) {
			continue
		}
		c, ok, e := r.raw.ResourceCoalition(ctx, candidate.identity)
		if e != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			continue
		}
		if ok && c == cohort {
			out = append(out, candidate)
		}
	}
	after, e := r.owner.Identity(ctx, r.inspector)
	if e != nil {
		return nil, e
	}
	if !sameDesktopIdentity(after, id) || !r.valid() {
		return nil, processidentity.ErrChanged
	}
	return out, nil
}
func deduplicateResourceTargets(in []resourceTarget) []resourceTarget {
	out := make([]resourceTarget, 0, len(in))
	seen := map[processKey]bool{}
	for _, t := range in {
		k := processKey{t.identity.PID, t.identity.Birth}
		if seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, t)
	}
	return out
}

func (r *DesktopRegistration) ShutdownComplete() bool {
	if r == nil {
		return true
	}
	r.mu.Lock()
	done := r.done
	r.mu.Unlock()
	if done == nil {
		return false
	}
	select {
	case <-done:
		if scoped, ok := r.owner.(scopedDesktopOwner); ok {
			return scoped.shutdownComplete()
		}
		return true
	default:
		return false
	}
}

// beginSample retains the registration and, for a kernel peer, its live sampling
// capability through final publication. Raw native sampling uses the returned
// context; ordinary daemon/collector targets keep their own context.
func (r *DesktopRegistration) beginSample(ctx context.Context) (context.Context, func(), error) {
	if r == nil || !r.begin() {
		return nil, nil, errors.New("desktop registration is revoked")
	}
	if scoped, ok := r.owner.(scopedDesktopOwner); ok {
		owned, release, err := scoped.sampleLease(ctx, r.inspector)
		if err != nil {
			r.active.Done()
			return nil, nil, err
		}
		// Registration shutdown is independent of the borrowed peer lifetime.
		sampleContext, cancel := context.WithCancel(owned)
		callbackDone := make(chan struct{})
		stop := context.AfterFunc(r.scope, func() { defer close(callbackDone); cancel() })
		cleanup := func() {
			if !stop() {
				<-callbackDone
			}
			cancel()
			release()
			r.active.Done()
		}
		if r.scope.Err() != nil || sampleContext.Err() != nil {
			cleanup()
			return nil, nil, errors.New("desktop registration is revoked")
		}
		return sampleContext, cleanup, nil
	}
	return ctx, r.active.Done, nil
}
func desktopResourceLabel(label string) bool {
	return label == "desktop" || strings.HasPrefix(label, "ui-")
}
