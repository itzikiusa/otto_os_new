// Package postmansync implements the source return-only Postman account sync.
// Its fixed public origin is chosen by the daemon; imported documents remain
// owned by the existing frontend import pipeline.
package postmansync

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"golang.org/x/net/http/httpguts"
	"io"
	"net/http"
	"otto/internal/access"
	"otto/internal/apiclient"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/dbdrivers/tlsroots"
	"otto/internal/identity"
	"otto/internal/netguard"
	"otto/internal/orderedjson"
	"otto/internal/secrets"
	"otto/internal/serdejson"
	"otto/internal/state"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"time"
)

const SecretRef = "apiclient-postman"
const Origin = "https://api.getpostman.com"
const MaxItems = 200
const RequestTimeout = 30 * time.Second

type Request struct {
	APIKey   *string `json:"api_key"`
	Remember bool    `json:"remember"`
}
type Failure struct {
	Name  string `json:"name"`
	Error string `json:"error"`
}
type Result struct {
	Collections  []any     `json:"collections"`
	Environments []any     `json:"environments"`
	Failed       []Failure `json:"failed"`
	Remembered   bool      `json:"remembered"`
}

// MarshalJSON keeps raw serde Value number kinds even when a document is a
// scalar/array rather than an object with its own ordered JSON marshaler.
func (r Result) MarshalJSON() ([]byte, error) {
	value := orderedjson.New()
	value.Set("collections", r.Collections)
	value.Set("environments", r.Environments)
	value.Set("failed", r.Failed)
	value.Set("remembered", r.Remembered)
	return orderedjson.Marshal(value)
}

type Options struct {
	Context    context.Context
	Store      *state.Store
	Repository *apiclient.Repository
	Secrets    secrets.SecretStore
	// Transport is an optional trusted host transport prototype. Requests retain
	// the fixed public URL and TLS verification; private tests dial an owned TLS
	// peer with an actual certificate, never a synthetic response callback.
	Transport *http.Transport
}
type Service struct {
	store      *state.Store
	repo       *apiclient.Repository
	secrets    secrets.SecretStore
	roles      *access.RoleChecker
	transport  *http.Transport
	ctx        context.Context
	cancel     context.CancelFunc
	mu         sync.Mutex
	closed     bool
	operations sync.WaitGroup
	done       chan struct{}
}

func nilSecret(store secrets.SecretStore) bool {
	if store == nil {
		return true
	}
	v := reflect.ValueOf(store)
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface, reflect.Map, reflect.Func, reflect.Chan, reflect.Slice:
		return v.IsNil()
	}
	return false
}
func New(o Options) (*Service, error) {
	if o.Context == nil || o.Store == nil || o.Store.Reader == nil || o.Store.Writer == nil || !o.Repository.UsesStore(o.Store) || nilSecret(o.Secrets) {
		return nil, errors.New("Postman sync requires actual lifetime, same repository/Store and SecretStore")
	}
	if e := o.Context.Err(); e != nil {
		return nil, e
	}
	tr := o.Transport
	if tr == nil {
		var ok bool
		tr, ok = http.DefaultTransport.(*http.Transport)
		if !ok {
			return nil, errors.New("Postman sync requires an actual HTTP transport")
		}
	}
	tr = tr.Clone()
	if tr.TLSClientConfig == nil {
		tr.TLSClientConfig = &tls.Config{}
	}
	if tr.TLSClientConfig.InsecureSkipVerify {
		return nil, errors.New("Postman sync requires TLS certificate verification")
	}
	tr.TLSClientConfig.ServerName = ""
	if tr.TLSClientConfig.RootCAs == nil {
		roots, e := tlsroots.Pool(nil)
		if e != nil {
			return nil, e
		}
		tr.TLSClientConfig.RootCAs = roots
		tr.TLSClientConfig.VerifyConnection = tlsroots.ChainVerifier(roots)
	}
	// Source selects one thirty-second complete GET budget, not independent
	// shorter TLS/response-header phases. No automatic compression is enabled.
	tr.TLSHandshakeTimeout = 0
	tr.ResponseHeaderTimeout = 0
	tr.DisableCompression = true
	ctx, cancel := context.WithCancel(o.Context)
	return &Service{store: o.Store, repo: o.Repository, secrets: o.Secrets, roles: access.NewRoleChecker(o.Store), transport: tr, ctx: ctx, cancel: cancel}, nil
}
func (s *Service) UsesRepository(repo *apiclient.Repository) bool {
	return s != nil && repo != nil && s.repo == repo
}
func (s *Service) UsesStore(store *state.Store) bool {
	return s != nil && store != nil && s.store == store && s.repo.UsesStore(store)
}
func (s *Service) begin(parent context.Context) (context.Context, func(), error) {
	if parent == nil {
		return nil, nil, errors.New("Postman sync requires request context")
	}
	if e := parent.Err(); e != nil {
		return nil, nil, e
	}
	s.mu.Lock()
	if s.closed || s.ctx.Err() != nil {
		s.mu.Unlock()
		return nil, nil, core.Error{Kind: core.Conflict, Detail: "Postman sync service is closed"}
	}
	s.operations.Add(1)
	s.mu.Unlock()
	ctx, cancel := context.WithCancel(parent)
	joined := make(chan struct{})
	stop := context.AfterFunc(s.ctx, func() { defer close(joined); cancel() })
	return ctx, func() {
		if !stop() {
			<-joined
		}
		cancel()
		s.operations.Done()
	}, nil
}

// Close fences/cancels and joins requests, including borrowed synchronous
// credential operations. A deadline retains ownership for a later Close retry.
func (s *Service) Close(ctx context.Context) error {
	if s == nil {
		return nil
	}
	if ctx == nil {
		return errors.New("Postman sync Close requires context")
	}
	s.mu.Lock()
	if !s.closed {
		s.closed = true
		s.cancel()
		s.done = make(chan struct{})
		go func() { s.operations.Wait(); close(s.done) }()
	}
	done := s.done
	s.mu.Unlock()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (s *Service) client() *http.Client {
	return &http.Client{Transport: s.transport.Clone(), Timeout: RequestTimeout, CheckRedirect: netguard.SourceRedirectPolicy}
}
func get(value any, key string) (any, bool) {
	o, ok := value.(*orderedjson.Object)
	if !ok || o == nil {
		return nil, false
	}
	return o.Get(key)
}
func textValue(value any) string { s, _ := value.(string); return s }
func listed(value any, key string) []any {
	v, _ := get(value, key)
	items, _ := v.([]any)
	return items
}
func statusDisplay(code int) string {
	reason := http.StatusText(code)
	switch code {
	case 413:
		reason = "Payload Too Large"
	case 414:
		reason = "URI Too Long"
	case 416:
		reason = "Range Not Satisfiable"
	}
	if reason == "" {
		reason = "<unknown status code>"
	}
	return strconv.Itoa(code) + " " + reason
}
func postmanGet(ctx context.Context, client *http.Client, key, rawURL string) (any, error) {
	if !strings.HasPrefix(rawURL, "https://") {
		return nil, errors.New("postman api url must be https")
	}
	if !httpguts.ValidHeaderFieldValue(key) {
		return nil, errors.New("request failed: builder error")
	}
	u, e := netguard.ParseURL(rawURL)
	if e != nil {
		return nil, fmt.Errorf("request failed: builder error")
	}
	req, e := http.NewRequestWithContext(ctx, "GET", u.String(), nil)
	if e != nil {
		return nil, errors.New("request failed: builder error")
	}
	req.Header.Set("x-api-key", key)
	req.Header.Set("Accept", "*/*")
	req.Header.Set("User-Agent", "")
	resp, e := client.Do(req)
	if e != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("request failed: error sending request for url (%s)", u.String())
	}
	defer resp.Body.Close()
	raw, readError := io.ReadAll(resp.Body)
	if e = ctx.Err(); e != nil {
		return nil, e
	}
	// Source resp.json().await.unwrap_or(Null), including malformed JSON/body
	// failures. A successful HTTP status remains successful with a null Value.
	var body any
	if readError == nil {
		body, _ = orderedjson.Decode(raw)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		errorObject, _ := get(body, "error")
		message, _ := get(errorObject, "message")
		detail := "HTTP " + statusDisplay(resp.StatusCode)
		if msg := textValue(message); msg != "" {
			detail += ": " + msg
		}
		return nil, errors.New(detail)
	}
	return body, nil
}
func (s *Service) Sync(parent context.Context, wid string, user identity.User, in Request) (Result, error) {
	ctx, finish, e := s.begin(parent)
	if e != nil {
		return Result{}, e
	}
	defer finish()
	if e = s.roles.Check(ctx, user, wid, auth.Editor); e != nil {
		return Result{}, e
	}
	if e = ctx.Err(); e != nil {
		return Result{}, e
	}
	stored := map[string]string{}
	if raw, ok, readError := s.secrets.Get(SecretRef); readError == nil && ok {
		if value, parseError := serdejson.ParseStringMap([]byte(raw)); parseError == nil {
			stored = value
		}
	}
	if e = ctx.Err(); e != nil {
		return Result{}, e
	}
	key := ""
	explicit := false
	if in.APIKey != nil {
		key = strings.TrimSpace(*in.APIKey)
		explicit = key != ""
	}
	if !explicit {
		var ok bool
		key, ok = stored["api_key"]
		if !ok {
			return Result{}, core.Error{Kind: core.Invalid, Detail: "no Postman API key — provide one (postman.co → Settings → API keys)"}
		}
	}
	client := s.client()
	defer client.CloseIdleConnections()
	listing, e := postmanGet(ctx, client, key, Origin+"/collections")
	if e != nil {
		if ctx.Err() != nil {
			return Result{}, ctx.Err()
		}
		return Result{}, core.Error{Kind: core.Upstream, Detail: "Postman API: " + e.Error()}
	}
	out := Result{Collections: []any{}, Environments: []any{}, Failed: []Failure{}}
	collections := listed(listing, "collections")
	if len(collections) > MaxItems {
		out.Failed = append(out.Failed, Failure{Name: fmt.Sprintf("(cap) %d more collections", len(collections)-MaxItems), Error: "sync fetches at most 200 per run"})
	}
	fetch := func(items []any, kind, member string, dest *[]any) error {
		for i, item := range items {
			if i >= MaxItems {
				break
			}
			uidValue, _ := get(item, "uid")
			uid := textValue(uidValue)
			nameValue, _ := get(item, "name")
			name, ok := nameValue.(string)
			if !ok {
				name = uid
			}
			value, fetchError := postmanGet(ctx, client, key, Origin+"/"+kind+"/"+uid)
			if e := ctx.Err(); e != nil {
				return e
			}
			if fetchError != nil {
				out.Failed = append(out.Failed, Failure{Name: name, Error: fetchError.Error()})
				continue
			}
			if doc, ok := get(value, member); ok {
				*dest = append(*dest, doc)
			} else {
				out.Failed = append(out.Failed, Failure{Name: name, Error: "response had no '" + member + "'"})
			}
		}
		return nil
	}
	if e = fetch(collections, "collections", "collection", &out.Collections); e != nil {
		return Result{}, e
	}
	envListing, e := postmanGet(ctx, client, key, Origin+"/environments")
	if ctx.Err() != nil {
		return Result{}, ctx.Err()
	}
	if e != nil {
		out.Failed = append(out.Failed, Failure{Name: "(environments)", Error: e.Error()})
	} else if e = fetch(listed(envListing, "environments"), "environments", "environment", &out.Environments); e != nil {
		return Result{}, e
	}
	_, out.Remembered = stored["api_key"]
	if in.Remember && in.APIKey != nil {
		if e = ctx.Err(); e != nil {
			return Result{}, e
		}
		raw, e := orderedjson.Marshal(map[string]string{"api_key": key})
		if e != nil {
			return Result{}, core.Error{Kind: core.Internal, Detail: "secret blob serialize: " + e.Error()}
		}
		if e = s.secrets.Put(SecretRef, string(raw)); e != nil {
			return Result{}, e
		}
		out.Remembered = true
	}
	return out, nil
}
