package apiclient

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sync"
	"time"
)

// PreparedStream holds actual executor admission and cookie/tunnel leases until
// Close. The adapter must close it after joining its socket/response readers.
// Preparation intentionally runs no request scripts/history: source streams do neither.
type PreparedStream struct {
	ctx       context.Context
	cancel    context.CancelFunc
	request   *http.Request
	client    *http.Client
	executor  *Executor
	local     bool
	timeout   time.Duration
	timeoutMS uint64
	secrets   []string
	done      func()
	once      sync.Once
	closeMu   sync.Mutex
	closed    bool
}

func (p *PreparedStream) Context() context.Context { return p.ctx }
func (p *PreparedStream) Scrub(text string) string {
	if p == nil {
		return text
	}
	return ScrubString(text, p.secrets)
}
func (p *PreparedStream) Close() {
	if p != nil {
		p.once.Do(func() {
			p.cancel()
			p.closeMu.Lock()
			p.closed = true
			done := p.done
			p.closeMu.Unlock()
			done()
		})
	}
}
func (e *Executor) PrepareStream(parent context.Context, wid string, actor Actor, in ExecuteRequest) (result *PreparedStream, err error) {
	ctx, release, err := e.operation(parent)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	releases := []func(){release}
	success := false
	defer func() {
		if !success {
			cancel()
			for i := len(releases) - 1; i >= 0; i-- {
				releases[i]()
			}
		}
	}()
	vars, env, blob, err := e.repo.environmentState(ctx, wid, in.EnvironmentID, true, e)
	if err != nil {
		return nil, err
	}
	original := cloneObject(vars)
	// Source ignores non-object overrides for streams; no ad-hoc validation is added.
	if overrides, ok := in.Vars.(map[string]any); ok {
		for k, v := range overrides {
			vars[k] = v
		}
	}
	if err = e.authorizeSecrets(ctx, wid, actor, in, vars, original, env, blob); err != nil {
		return nil, err
	}
	usesEnvSecret := env != nil && usesEnvironmentSecret(in, vars, blob, env.SecretKeys)
	resolved, authSecrets, err := e.resolveAuth(ctx, wid, in.Auth)
	if err != nil {
		return nil, err
	}
	in.Auth = resolved
	ctx, proxy, dropTunnel, err := e.acquireTunnel(ctx, wid, actor.UserID, in.SSHConnectionID)
	if err != nil {
		return nil, err
	}
	releases = append(releases, dropTunnel)
	local, _ := e.localAllowed(ctx, wid)
	target := Substitute(in.URL, vars)
	secretValues := make([]string, 0, len(authSecrets)+len(blob))
	for _, v := range authSecrets {
		if v != "" {
			secretValues = append(secretValues, v)
			if sub := Substitute(v, vars); sub != "" && sub != v {
				secretValues = append(secretValues, sub)
			}
		}
	}
	for _, v := range blob {
		if v != "" {
			secretValues = append(secretValues, v)
		}
	}
	values := append([]string(nil), secretValues...)
	for _, v := range vars {
		if x, ok := v.(string); ok {
			values = append(values, x)
		}
	}
	if m, ok := resolved.(map[string]any); ok {
		for _, v := range m {
			if x, ok := v.(string); ok {
				values = append(values, x)
			}
		}
	}
	fail := func(err error) (*PreparedStream, error) {
		return nil, fmt.Errorf("%s", ScrubString(err.Error(), values))
	}
	switch {
	case proxy != "":
		if err = precheckStreamTunnelled(target); err != nil {
			return fail(err)
		}
	case local:
		if err = precheckStreamAllowLocal(target, false); err != nil {
			return fail(err)
		}
	default:
		if err = e.guard.CheckURL(ctx, target); err != nil {
			return fail(err)
		}
	}
	credentialed := usesEnvSecret || apiKeyHeaderSet(in.Auth)
	client, dropClient, err := e.clientViaWith(wid, actor.UserID, local, in, proxy, credentialed)
	if err != nil {
		return fail(err)
	}
	releases = append(releases, dropClient)
	request, err := buildRequest(ctx, in, vars, target)
	if err != nil {
		return fail(err)
	}
	success = true
	return &PreparedStream{ctx: ctx, cancel: cancel, request: request, client: client, executor: e, local: local, timeout: timeoutDuration(in.TimeoutMS), timeoutMS: effectiveTimeoutMS(in.TimeoutMS), secrets: secretValues, done: func() {
		for i := len(releases) - 1; i >= 0; i-- {
			releases[i]()
		}
	}}, nil
}
func (p *PreparedStream) OpenSSE() (*http.Response, error) {
	ctx, cancel := context.WithCancel(p.ctx)
	q := p.request.Clone(ctx)
	q.Header = q.Header.Clone()
	q.Header.Add("Accept", "text/event-stream")
	// reqwest applies client defaults on send, while WS build-only has no default UA.
	if _, present := q.Header["User-Agent"]; !present {
		q.Header.Set("User-Agent", "Otto-ApiClient/1.0")
	}
	fired := make(chan struct{})
	timer := time.AfterFunc(p.timeout, func() { cancel(); close(fired) })
	resp, err := sendAPIRequest(p.client, q)
	if !timer.Stop() {
		<-fired
		if resp != nil {
			resp.Body.Close()
		}
		cancel()
		return nil, fmt.Errorf("no response from the server within %d ms", p.timeoutMS)
	}
	if err != nil {
		cancel()
		var u *url.Error
		if errors.As(err, &u) && u.Err != nil {
			err = u.Err
		}
		return nil, errors.New(p.Scrub(err.Error()))
	}
	resp.Body = &streamBody{ReadCloser: resp.Body, cancel: cancel}
	return resp, nil
}

// StreamConnectTimeout is the source effective timeout for the entire WS preparation/handshake.
func StreamConnectTimeout(in ExecuteRequest) time.Duration { return timeoutDuration(in.TimeoutMS) }
