package apiclient

import (
	"bytes"
	"compress/flate"
	"compress/gzip"
	"compress/zlib"
	"context"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"golang.org/x/net/http/httpguts"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"otto/internal/apiclient/scripts"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/netguard"
	"otto/internal/secrets"
	"otto/internal/sqlast"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// Executor's dependencies are the rewrite's actual state/secret/guard services.
// It does not borrow browser network/cookies or the installed source daemon.
type Executor struct {
	lifetime        context.Context
	cancel          context.CancelFunc
	admission       sync.Mutex
	closing         bool
	executions      sync.WaitGroup
	closeOnce       sync.Once
	events          *events.Bus
	repo            *Repository
	guard           *netguard.Guard
	secrets         secrets.SecretStore
	scripts         *scripts.ConfinedRunner
	matcher         sqlast.RegexMatcher
	stepEvaluator   StepEvaluator
	tunnels         *Tunnels
	pruner          *historyPruner
	mu              sync.Mutex
	clients         map[string]cachedHTTP
	settingsClients map[string]cachedHTTP
	jars            map[string]cachedJar
	bodies          []rawBody
	bodyBytes       int
}
type cachedHTTP struct {
	client *http.Client
	used   time.Time
	scope  string
}
type cachedJar struct {
	jar    *inspectableCookieJar
	used   time.Time
	active int
}

type ExecutorOptions struct {
	Guard *netguard.Guard
	// Borrowed production capabilities: fresh confined jobs share the actual
	// supervisor, and regex assertions share the existing syntax-worker client.
	Scripts       *scripts.ConfinedRunner
	Matcher       sqlast.RegexMatcher
	StepEvaluator StepEvaluator
	Tunnels       *Tunnels
}

func NewExecutor(repo *Repository, store secrets.SecretStore, bus *events.Bus) (*Executor, error) {
	return NewExecutorWithOptions(repo, store, bus, ExecutorOptions{})
}
func NewExecutorWithOptions(repo *Repository, store secrets.SecretStore, bus *events.Bus, options ExecutorOptions) (*Executor, error) {
	if repo == nil || repo.store == nil || repo.store.Reader == nil || repo.store.Writer == nil || store == nil || bus == nil {
		return nil, errors.New("API-client executor requires owned repository, secrets and events")
	}
	if options.Tunnels != nil && !options.Tunnels.UsesStore(repo.store) {
		return nil, errors.New("API SSH tunnels must borrow the same Store")
	}
	guard := options.Guard
	if guard == nil {
		guard = &netguard.Guard{}
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Executor{repo: repo, secrets: store, events: bus, guard: guard, scripts: options.Scripts, matcher: options.Matcher, stepEvaluator: options.StepEvaluator, tunnels: options.Tunnels, lifetime: ctx, cancel: cancel, clients: map[string]cachedHTTP{}, jars: map[string]cachedJar{}}, nil
}
func (e *Executor) EventBus() *events.Bus { return e.events }

func (e *Executor) localAllowed(ctx context.Context, wid string) (bool, error) {
	var raw string
	if err := e.repo.store.Reader.QueryRowContext(ctx, "SELECT settings_json FROM workspaces WHERE id=?", wid).Scan(&raw); err != nil {
		return false, repoError("workspace", err)
	}
	m, _ := decodeValue(raw).(map[string]any)
	api, _ := m["api_client"].(map[string]any)
	allowed, _ := api["allow_local"].(bool)
	return allowed, nil
}
func effectiveTimeoutMS(ms *uint64) uint64 {
	if ms == nil || *ms == 0 {
		return 60000
	}
	return *ms
}
func timeoutDuration(ms *uint64) time.Duration {
	n := effectiveTimeoutMS(ms)
	// Go timers have a signed nanosecond range; never wrap a source u64 timeout
	// into an immediate/negative deadline. Values beyond it remain a documented
	// timer-range limitation rather than the former incorrect 60second cap.
	if n > uint64(math.MaxInt64/int64(time.Millisecond)) {
		return time.Duration(math.MaxInt64)
	}
	return time.Duration(n) * time.Millisecond
}

func authValues(auth any) []string {
	out := []string{}
	if m, ok := auth.(map[string]any); ok {
		for _, k := range secretMembers(stringField(m, "type", "none")) {
			if v, ok := m[k].(string); ok && v != "" {
				out = append(out, v)
			}
		}
	}
	return out
}
func applyAuth(q *http.Request, auth any, vars map[string]any, query *[][2]string) error {
	m, _ := auth.(map[string]any)
	kind := stringField(m, "type", "none")
	resolve := func(k string) string { return Substitute(stringField(m, k, ""), vars) }
	switch kind {
	case "bearer":
		if token := resolve("token"); token != "" {
			if !httpguts.ValidHeaderFieldValue("Bearer " + token) {
				return errors.New("invalid bearer token")
			}
			q.Header.Set("Authorization", "Bearer "+token)
		}
	case "oauth2":
		if token := resolve("access_token"); token != "" {
			kind := stringField(m, "token_type", "Bearer")
			if kind == "" {
				kind = "Bearer"
			}
			value := kind + " " + token
			if !httpguts.ValidHeaderFieldValue(value) {
				return errors.New("invalid oauth2 token")
			}
			q.Header.Set("Authorization", value)
		}
	case "basic":
		user, pass := resolve("username"), resolve("password")
		if user != "" || pass != "" {
			q.SetBasicAuth(user, pass)
		}
	case "api_key":
		key, value := resolve("key"), resolve("value")
		if key != "" {
			if stringField(m, "in", "header") == "query" {
				*query = append(*query, [2]string{key, value})
			} else {
				if !httpguts.ValidHeaderFieldName(key) {
					return fmt.Errorf("invalid api_key header name '%s'", key)
				}
				if !httpguts.ValidHeaderFieldValue(value) {
					return errors.New("invalid api_key header value")
				}
				q.Header.Set(key, value)
			}
		}
	}
	return nil
}
func encodePairs(pairs [][2]string) string {
	parts := make([]string, 0, len(pairs))
	for _, p := range pairs {
		parts = append(parts, url.QueryEscape(p[0])+"="+url.QueryEscape(p[1]))
	}
	return strings.Join(parts, "&")
}
func (e *Executor) Execute(ctx context.Context, wid, user string, in ExecuteRequest) (Response, error) {
	return e.ExecuteFor(ctx, wid, Actor{UserID: user}, in)
}
func (e *Executor) ExecuteFor(ctx context.Context, wid string, actor Actor, in ExecuteRequest) (Response, error) {
	ctx, release, admissionErr := e.operation(ctx)
	if admissionErr != nil {
		return Response{}, admissionErr
	}
	defer release()

	if in.DebugSessionID != nil {
		return Response{}, invalid("no live debug session: " + strings.TrimSpace(*in.DebugSessionID))
	}

	bindVars, env, envBlob, err := e.repo.environmentState(ctx, wid, in.EnvironmentID, true, e)
	if err != nil {
		return Response{}, err
	}
	vars := cloneObject(bindVars)
	if in.Vars != nil {
		overrides, ok := in.Vars.(map[string]any)
		if !ok {
			return Response{}, invalid("vars must be a JSON object")
		}
		if err = CheckOverrideVars(overrides); err != nil {
			return Response{}, invalid(err.Error())
		}
		for k, v := range overrides {
			vars[k] = v
		}
	}
	if err = e.authorizeSecrets(ctx, wid, actor, in, vars, bindVars, env, envBlob); err != nil {
		return Response{}, err
	}
	usesEnvSecret := env != nil && usesEnvironmentSecret(in, vars, envBlob, env.SecretKeys)
	originalAuth := in.Auth
	resolved, values, err := e.resolveAuth(ctx, wid, in.Auth)
	if err != nil {
		return Response{}, err
	}
	in.Auth = resolved
	for _, value := range envBlob {
		values = append(values, value)
	}
	for i, value := range values {
		values[i] = Substitute(value, vars)
	}
	start := time.Now()
	response, sendErr := e.sendAttachedWith(ctx, wid, actor.UserID, in, vars, !actor.Agent, !actor.Agent, usesEnvSecret)
	if sendErr != nil {
		sendErr = core.Error{Kind: core.Upstream, Detail: ScrubString(sendErr.Error(), values)}
	}
	in.Auth = originalAuth
	e.recordExecution(ctx, wid, actor, in, historyResponse(response, values), sendErr, values, time.Since(start).Milliseconds())
	if actor.Agent {
		scrubResponse(&response, values)
		response.BodyBase64 = ""
		response.BodyID = nil
	}
	return response, sendErr
}
func (e *Executor) send(ctx context.Context, wid, user string, in ExecuteRequest, vars map[string]any, attachRaw bool) (Response, error) {
	return e.sendAttached(ctx, wid, user, in, vars, attachRaw, attachRaw)
}

// Saved callers receive image previews but cannot download parked bodies;
// automation steps need neither. The HTTP/cookie/guard path remains shared.
func (e *Executor) sendAttached(ctx context.Context, wid, user string, in ExecuteRequest, vars map[string]any, download, inlineImages bool) (Response, error) {
	return e.sendAttachedWith(ctx, wid, user, in, vars, download, inlineImages, false)
}
func (e *Executor) sendAttachedWith(ctx context.Context, wid, user string, in ExecuteRequest, vars map[string]any, download, inlineImages, credentialed bool) (Response, error) {
	routeContext, proxy, release, err := e.acquireTunnel(ctx, wid, user, in.SSHConnectionID)
	if err != nil {
		return Response{}, err
	}
	defer release()
	return e.sendRoutedWith(routeContext, wid, user, in, vars, download, inlineImages, proxy, credentialed)
}

// sendRouted receives only a route resolved by the trusted saved/ad-hoc/step
// engine. It never turns a rejected proxy into direct target delivery.
func (e *Executor) sendRouted(ctx context.Context, wid, user string, in ExecuteRequest, vars map[string]any, download, inlineImages bool, proxy string) (Response, error) {
	return e.sendRoutedWith(ctx, wid, user, in, vars, download, inlineImages, proxy, false)
}
func (e *Executor) sendRoutedWith(ctx context.Context, wid, user string, in ExecuteRequest, vars map[string]any, download, inlineImages bool, proxy string, credentialed bool) (Response, error) {
	credentialed = credentialed || apiKeyHeaderSet(in.Auth)
	local, err := e.localAllowed(ctx, wid)
	if err != nil {
		return Response{}, err
	}
	target := Substitute(in.URL, vars)
	if !local && proxy == "" {
		if err = e.guard.CheckURL(ctx, target); err != nil {
			return Response{}, err
		}
	}
	client, release, err := e.clientViaWith(wid, user, local, in, proxy, credentialed)
	if err != nil {
		return Response{}, err
	}
	defer release()
	ctx, cancel := context.WithTimeout(ctx, timeoutDuration(in.TimeoutMS))
	defer cancel()
	q, err := buildRequest(ctx, in, vars, target)
	if err != nil {
		return Response{}, err
	}
	headerCount := 0
	for _, values := range q.Header {
		headerCount += len(values)
	}
	// Reqwest's generated multipart Content-Type belongs to the body builder,
	// not its explicit HeaderMap; source trace excludes that generated field.
	if in.BodyMode == "multipart" {
		headerCount -= len(q.Header.Values("Content-Type"))
	}
	if _, present := q.Header["User-Agent"]; !present {
		q.Header.Set("User-Agent", "Otto-ApiClient/1.0")
	}
	if _, present := q.Header["Accept-Encoding"]; !present {
		q.Header.Set("Accept-Encoding", "gzip, deflate")
	}
	bodyDescription := ""
	if in.BodyMode != "" && in.BodyMode != "none" {
		bodyDescription = ", " + in.BodyMode + " body"
	}
	trace := []TraceStep{{Label: "Request", Detail: q.Method + " " + target, Level: "info"}, {Label: "Sent request", Detail: fmt.Sprintf("%d header(s)%s", headerCount, bodyDescription), Level: "info"}}
	if proxy != "" {
		trace = append(trace, TraceStep{Label: "SSH tunnel", Detail: "routed via SOCKS5 over SSH", Level: "info"})
	}
	start := time.Now()
	resp, err := sendAPIRequest(client, q)
	if err != nil {
		return Response{}, describeSendError(err, effectiveTimeoutMS(in.TimeoutMS))
	}
	defer resp.Body.Close()
	ttfb := time.Since(start).Milliseconds()
	trace = append(trace, TraceStep{Label: "Waiting (TTFB)", Detail: "time to first response byte (includes connect + TLS)", MS: &ttfb, Level: "timing"})
	if resp.Request.URL.String() != target {
		trace = append(trace, TraceStep{Label: "Redirected", Detail: "→ " + resp.Request.URL.String(), Level: "redirect"})
	}
	if in.FollowRedirects == nil || *in.FollowRedirects {
		if note := unfollowedRedirectNote(resp.StatusCode, resp.Request.URL, resp.Header.Get("Location"), credentialed, !local && proxy == ""); note != "" {
			trace = append(trace, TraceStep{Label: "Redirect not followed", Detail: note, Level: "error"})
		}
	}
	isHead := q.Method == http.MethodHead
	bodyReader, decodedEncoding, err := decodeResponseEncoding(resp, isHead)
	if err != nil {
		return Response{}, describeSendError(err, effectiveTimeoutMS(in.TimeoutMS))
	}
	if bodyReader != resp.Body {
		defer bodyReader.Close()
	}
	ct := resp.Header.Get("Content-Type")
	var content *string
	if ct != "" {
		content = &ct
	}
	headers := []any{}
	for k, vs := range resp.Header {
		for _, v := range vs {
			headers = append(headers, map[string]any{"key": strings.ToLower(k), "value": v})
		}
	}
	downloadStart := time.Now()
	var (
		raw        []byte
		totalBytes int64
		skipped    bool
	)
	retainFull := download || (inlineImages && isImageContentType(ct))
	if !isHead && !decodedEncoding && resp.ContentLength > maxInlineBody {
		skipped = true
		totalBytes = resp.ContentLength
	} else if !isHead {
		raw, totalBytes, err = readResponseBody(bodyReader, retainFull)
		if err != nil {
			return Response{}, describeSendError(err, effectiveTimeoutMS(in.TimeoutMS))
		}
	}
	downloadMS := time.Since(downloadStart).Milliseconds()
	durationMS := time.Since(start).Milliseconds()
	level := "error"
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		level = "success"
	}
	downloadDetail := humanBytes(int(min(totalBytes, int64(maxInlineBody+1))))
	if skipped {
		downloadDetail = fmt.Sprintf("skipped (> %s)", humanBytes(maxInlineBody))
	}
	trace = append(trace, TraceStep{Label: "Downloaded", Detail: downloadDetail, MS: &downloadMS, Level: "timing"}, TraceStep{Label: "Completed", Detail: fmt.Sprintf("%d %s", resp.StatusCode, http.StatusText(resp.StatusCode)), MS: &durationMS, Level: level})
	result := Response{Status: uint16(resp.StatusCode), StatusText: http.StatusText(resp.StatusCode), Headers: headers, ContentType: content, DurationMS: durationMS, SizeBytes: totalBytes, Trace: trace}
	if skipped || totalBytes > maxInlineBody {
		result.TooLarge = true
		return result, nil
	}
	prefix := raw[:min(len(raw), previewBufMax)]
	text := decodeBodyText(prefix, ct)
	if totalBytes > int64(len(prefix)) || len(text) > maxTextDisplay {
		cut := min(maxTextDisplay, len(text))
		if cut < len(text) {
			for cut > 0 && !utf8.RuneStart(text[cut]) {
				cut--
			}
		}
		text = text[:cut]
		result.Truncated = true
	}
	result.Body = text
	if inlineImages && isImageContentType(ct) && len(raw) <= 5*1024*1024 {
		result.BodyBase64 = base64.StdEncoding.EncodeToString(raw)
	} else if download && len(raw) > 0 && (result.Truncated || !bytes.Equal(raw, []byte(result.Body))) {
		id := e.parkBody(wid, user, content, raw)
		result.BodyID = &id
	}
	return result, nil
}
func scrubResponse(resp *Response, values []string) {
	resp.Body = ScrubString(resp.Body, values)
	if headers, ok := resp.Headers.([]any); ok {
		for _, v := range headers {
			if m, ok := v.(map[string]any); ok {
				if value, ok := m["value"].(string); ok {
					if strings.EqualFold(stringField(m, "key", ""), "set-cookie") {
						m["value"] = SecretMask
					} else {
						m["value"] = ScrubString(value, values)
					}
				}
			}
		}
	}
	for i := range resp.Trace {
		resp.Trace[i].Detail = ScrubString(resp.Trace[i].Detail, values)
	}
}
func (e *Executor) recordExecution(ctx context.Context, wid string, actor Actor, in ExecuteRequest, response Response, sendErr error, values []string, duration int64) {
	request := map[string]any{"method": in.Method, "url": ScrubString(in.URL, values), "headers": maskRows(in.Headers), "query": maskRows(in.Query), "auth": RedactAuth(in.Auth), "body": ScrubString(in.Body, values), "body_mode": in.BodyMode, "source": map[string]any{"kind": "human", "session_id": nil}, "request_id": nil, "name": nil}
	if source := actor.Provenance; source != nil && source.Agent {
		attribution := map[string]any{"kind": "agent", "session_id": source.SessionID}
		if source.SessionID == nil && source.Via != nil {
			attribution["via"] = *source.Via
		}
		request["source"] = attribution
	}
	capHistoryRequest(request)
	var snapshot any = response
	var status any = response.Status
	if sendErr != nil {
		status = nil
		snapshot = map[string]any{"error": sendErr.Error()}
	}
	raw := jsonText(snapshot)
	entryID := core.NewID()
	err := e.repo.store.WithWrite(context.WithoutCancel(ctx), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(context.WithoutCancel(ctx), "INSERT INTO api_history(id,workspace_id,method,url,status,duration_ms,request_json,response_json,executed_at) VALUES(?,?,?,?,?,?,?,?,?)", entryID, wid, in.Method, ScrubString(in.URL, values), status, duration, jsonText(request), raw, chronotime.Now().RFC3339())
		return err
	})
	if err == nil {
		e.scheduleHistoryPruneAt(wid, time.Now())
		kind := "human"
		var sessionID *string
		if source := actor.Provenance; source != nil && source.Agent {
			kind = "agent"
			sessionID = source.SessionID
		}
		_, _ = e.events.Publish(events.ApiHistoryAppended{WorkspaceID: wid, EntryID: entryID, Source: kind, SessionID: sessionID})
	}
}
func secretShaped(s string) bool {
	s = strings.ToLower(s)
	for _, needle := range []string{"token", "secret", "passw", "apikey", "api_key", "api-key", "authorization", "credential"} {
		if strings.Contains(s, needle) {
			return true
		}
	}
	return false
}
func maskRows(v any) any {
	rows, ok := v.([]any)
	if !ok {
		return v
	}
	out := []any{}
	for _, row := range rows {
		if m, ok := row.(map[string]any); ok {
			m = cloneObject(m)
			k := strings.ToLower(stringField(m, "key", ""))
			if secretShaped(k) || k == "cookie" || k == "set-cookie" {
				m["value"] = SecretMask
			}
			out = append(out, m)
		} else {
			out = append(out, row)
		}
	}
	return out
}

const (
	maxInlineBody     = 25 * 1024 * 1024
	maxCompressedBody = maxInlineBody + 1024*1024
	maxTextDisplay    = 512 * 1024
	previewBufMax     = maxTextDisplay + 4
)

func describeSendError(err error, timeoutMS uint64) error {
	if err == nil {
		return nil
	}
	var ngErr *netguard.Error
	if errors.As(err, &ngErr) {
		return err
	}
	var netErr net.Error
	if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &netErr) && netErr.Timeout()) {
		return fmt.Errorf("%w (request timeout %d ms)", err, timeoutMS)
	}
	if reason, ok := tlsCertErrorReason(err); ok {
		return fmt.Errorf("TLS certificate problem: %s (%w). Turn off TLS verification in the request's Settings only if you trust this server", reason, err)
	}
	return err
}

func tlsCertErrorReason(err error) (string, bool) {
	var unknownAuth x509.UnknownAuthorityError
	if errors.As(err, &unknownAuth) {
		return "it is signed by an unknown authority (self-signed or a private CA)", true
	}
	var hostErr x509.HostnameError
	if errors.As(err, &hostErr) {
		return "it is not valid for this host name", true
	}
	var invalidCert x509.CertificateInvalidError
	if errors.As(err, &invalidCert) {
		if invalidCert.Reason == x509.Expired {
			if invalidCert.Cert != nil && time.Now().Before(invalidCert.Cert.NotBefore) {
				return "it is not valid yet", true
			}
			return "it has expired", true
		}
		return "it was rejected", true
	}
	var certVerify *tls.CertificateVerificationError
	var sysRoots x509.SystemRootsError
	lower := strings.ToLower(err.Error())
	if errors.As(err, &certVerify) || errors.As(err, &sysRoots) || strings.Contains(lower, "x509:") || strings.Contains(lower, "certificate") {
		switch {
		case strings.Contains(lower, "unknown authority") || strings.Contains(lower, "unknown issuer") || strings.Contains(lower, "unknownissuer"):
			return "it is signed by an unknown authority (self-signed or a private CA)", true
		case strings.Contains(lower, "not yet valid") || strings.Contains(lower, "notyetvalid"):
			return "it is not valid yet", true
		case strings.Contains(lower, "expired"):
			return "it has expired", true
		case strings.Contains(lower, "not valid for") || strings.Contains(lower, "notvalidforname"):
			return "it is not valid for this host name", true
		case strings.Contains(lower, "revoked"):
			return "it has been revoked", true
		default:
			return "it was rejected", true
		}
	}
	return "", false
}

func isImageContentType(ct string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(ct)), "image/")
}

func decodeResponseEncoding(resp *http.Response, isHead bool) (io.ReadCloser, bool, error) {
	encoding := strings.ToLower(strings.TrimSpace(resp.Header.Get("Content-Encoding")))
	emptyBody := isHead || resp.StatusCode == http.StatusNoContent || resp.StatusCode == http.StatusNotModified || resp.StatusCode == http.StatusSwitchingProtocols || resp.ContentLength == 0
	switch encoding {
	case "gzip", "x-gzip":
		resp.Header.Del("Content-Encoding")
		resp.Header.Del("Content-Length")
		if emptyBody {
			return resp.Body, true, nil
		}
		limited := io.LimitReader(resp.Body, maxCompressedBody)
		var first [1]byte
		n, err := io.ReadFull(limited, first[:])
		if errors.Is(err, io.EOF) {
			return resp.Body, true, nil
		}
		if err != nil {
			return nil, true, err
		}
		reader, err := gzip.NewReader(io.MultiReader(bytes.NewReader(first[:n]), limited))
		if err != nil {
			return nil, true, err
		}
		return reader, true, nil
	case "deflate":
		resp.Header.Del("Content-Encoding")
		resp.Header.Del("Content-Length")
		if emptyBody {
			return resp.Body, true, nil
		}
		limited := io.LimitReader(resp.Body, maxCompressedBody)
		var head [2]byte
		n, err := io.ReadFull(limited, head[:])
		if errors.Is(err, io.EOF) {
			return resp.Body, true, nil
		}
		if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) {
			return nil, true, err
		}
		combined := io.MultiReader(bytes.NewReader(head[:n]), limited)
		if n == 2 && (head[0]&0x0f) == 8 && (head[0]>>4) <= 7 && (((uint16(head[0])<<8)|uint16(head[1]))%31) == 0 {
			reader, zerr := zlib.NewReader(combined)
			if zerr != nil {
				return nil, true, zerr
			}
			return reader, true, nil
		}
		return flate.NewReader(combined), true, nil
	default:
		return resp.Body, false, nil
	}
}

func readResponseBody(body io.Reader, retainFull bool) ([]byte, int64, error) {
	if retainFull {
		raw, err := io.ReadAll(io.LimitReader(body, maxInlineBody+1))
		return raw, int64(len(raw)), err
	}
	var buf []byte
	scratch := make([]byte, 32*1024)
	var total int64
	for total <= maxInlineBody {
		want := int64(len(scratch))
		if rem := int64(maxInlineBody+1) - total; rem < want {
			want = rem
		}
		n, err := body.Read(scratch[:want])
		if n > 0 {
			if len(buf) < previewBufMax {
				take := min(previewBufMax-len(buf), n)
				if len(buf)+take > cap(buf) && cap(buf)*2 > previewBufMax {
					grown := make([]byte, len(buf), previewBufMax)
					copy(grown, buf)
					buf = grown
				}
				buf = append(buf, scratch[:take]...)
			}
			total += int64(n)
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, total, err
		}
	}
	return buf, total, nil
}

func humanBytes(n int) string {
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	if n < 1024*1024 {
		return fmt.Sprintf("%.1f KB", float64(n)/1024)
	}
	return fmt.Sprintf("%.1f MB", float64(n)/(1024*1024))
}
