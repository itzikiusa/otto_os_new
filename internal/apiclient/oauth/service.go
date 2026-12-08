// Package oauth implements API Client's source one-use browser PKCE flows and
// direct token grants. Secrets, state and host policy remain concrete services.
package oauth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/http"
	"otto/internal/access"
	"otto/internal/apiclient"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/netguard"
	"otto/internal/secrets"
	"otto/internal/state"
	"reflect"
	"sync"
	"time"
)

const FlowTTL = 600 * time.Second
const FlowLimit = 256
const TokenTimeout = 30 * time.Second
const BrowserBodyLimit = 1024 * 1024
const DirectBodyLimit = 256 * 1024
const ExpiredHTML = "<!doctype html><title>Authorization expired</title><p>This authorization expired or was already used. Return to Otto and start again.</p>"
const SuccessHTML = "<!doctype html><title>Otto authorized</title><p>Authorization complete. The token is stored in Keychain. Return to Otto; you may close this tab.</p>"
const FailedHTML = "<!doctype html><title>Authorization failed</title><p>Authorization could not be completed. Return to Otto for details.</p>"

type Options struct {
	Context context.Context
	Store   *state.Store
	Secrets secrets.SecretStore
	Guard   *netguard.Guard
	BaseURL string
}
type Service struct {
	store   *state.Store
	repo    *apiclient.Repository
	secrets secrets.SecretStore
	guard   *netguard.Guard
	baseURL string
	roles   *access.RoleChecker
	grants  *access.GrantsRepo
	ctx     context.Context
	cancel  context.CancelFunc
	mu      sync.Mutex
	closed  bool
	flows   map[string]*flow
	jobs    sync.WaitGroup
	done    chan struct{}
}
type flow struct {
	wid, actorID          string
	snapshot              apiclient.OAuthCredentialSnapshot
	verifier, redirectURI string
	created               time.Time
	status                string
	error                 *string
}

func (flow) String() string { return "OAuthFlow(<redacted>)" }

type StartResponse struct {
	FlowID           string `json:"flow_id"`
	AuthorizationURL string `json:"authorization_url"`
	RedirectURI      string `json:"redirect_uri"`
	ExpiresIn        uint64 `json:"expires_in"`
}
type FlowStatus struct {
	Status    string  `json:"status"`
	Error     *string `json:"error"`
	RequestID string  `json:"request_id"`
}

func New(o Options) (*Service, error) {
	if o.Context == nil || o.Store == nil || o.Store.Reader == nil || o.Store.Writer == nil || o.Secrets == nil || o.Guard == nil || o.BaseURL == "" {
		return nil, errors.New("OAuth requires actual lifetime, state, secrets, guard and captured daemon BaseURL")
	}
	v := reflect.ValueOf(o.Secrets)
	if v.Kind() == reflect.Pointer && v.IsNil() {
		return nil, errors.New("OAuth secret store is nil")
	}
	if e := o.Context.Err(); e != nil {
		return nil, e
	}
	ctx, cancel := context.WithCancel(o.Context)
	return &Service{store: o.Store, repo: apiclient.NewRepository(o.Store), secrets: o.Secrets, guard: o.Guard, baseURL: o.BaseURL, roles: access.NewRoleChecker(o.Store), grants: access.NewGrantsRepo(o.Store), ctx: ctx, cancel: cancel, flows: map[string]*flow{}}, nil
}
func (s *Service) UsesStore(store *state.Store) bool { return s != nil && s.store == store }
func Challenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}
func randomToken() (string, error) {
	var b [32]byte
	if _, e := rand.Read(b[:]); e != nil {
		return "", e
	}
	return base64.RawURLEncoding.EncodeToString(b[:]), nil
}
func (s *Service) purgeLocked() {
	for state, f := range s.flows {
		if time.Since(f.created) >= FlowTTL {
			delete(s.flows, state)
		}
	}
}
func (s *Service) claim(state string) *flow {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.purgeLocked()
	f := s.flows[state]
	if f == nil || f.status != "pending" {
		return nil
	}
	f.status = "exchanging"
	copy := *f
	return &copy
}
func (s *Service) freshActor(ctx context.Context, id string) (identity.User, error) {
	u, e := identity.New(s.store).Get(ctx, id)
	if e != nil {
		return identity.User{}, errors.New("Authorization user no longer exists")
	}
	if u.Disabled {
		return identity.User{}, errors.New("Authorization user was disabled.")
	}
	return u, nil
}
func (s *Service) authorizeActor(ctx context.Context, f *flow) error {
	u, e := s.freshActor(ctx, f.actorID)
	if e != nil {
		return e
	}
	if e = s.roles.Check(ctx, u, f.wid, "editor"); e != nil {
		return e
	}
	cap, e := s.grants.CapabilityOf(ctx, u, access.ApiClient)
	if e != nil {
		return e
	}
	if cap < access.Edit {
		return errors.New("API Client access was revoked.")
	}
	return nil
}
func (s *Service) admit(parent context.Context) (context.Context, func(), error) {
	s.mu.Lock()
	if s.closed || s.ctx.Err() != nil {
		s.mu.Unlock()
		return nil, nil, core.Error{Kind: core.Upstream, Detail: "OAuth service is closed"}
	}
	s.jobs.Add(1)
	s.mu.Unlock()
	ctx, cancel := context.WithCancel(parent)
	done := make(chan struct{})
	stop := context.AfterFunc(s.ctx, func() { defer close(done); cancel() })
	return ctx, func() {
		if !stop() {
			<-done
		}
		cancel()
		s.jobs.Done()
	}, nil
}
func (s *Service) Close(ctx context.Context) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	if s.done == nil {
		s.closed = true
		s.cancel()
		s.done = make(chan struct{})
		done := s.done
		go func() { s.jobs.Wait(); s.mu.Lock(); clear(s.flows); s.mu.Unlock(); close(done) }()
	}
	done := s.done
	s.mu.Unlock()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-done:
		return nil
	}
}

// No pooled client escapes an admitted operation. It closes its idle transport
// before releasing the job; Close therefore joins all token-network ownership.
func closeClient(c *http.Client) {
	if c != nil {
		c.CloseIdleConnections()
	}
}
