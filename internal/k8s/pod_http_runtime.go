package k8s

import (
	"bufio"
	"bytes"
	"context"
	whatwg "github.com/nlnwa/whatwg-url/url"
	"io"
	"net"
	"net/http"
	"otto/internal/core"
	"strconv"
	"strings"
	"sync"
	"time"
)

type PodHTTPService struct {
	mu             sync.Mutex
	closed         bool
	ctx            context.Context
	cancel         context.CancelFunc
	work           sync.WaitGroup
	closeOnce      sync.Once
	pool           *PodGateways
	forwardOptions ForwardOptions
}

func NewPodHTTP(options ProxyOptions) *PodHTTPService {
	ctx, cancel := context.WithCancel(context.Background())
	return &PodHTTPService{ctx: ctx, cancel: cancel, pool: NewPodGateways(options), forwardOptions: ForwardOptions{Environment: options.Environment}}
}
func (s *PodHTTPService) Close() {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.closed = true
		s.cancel()
		s.mu.Unlock()
		s.pool.Close()
		s.work.Wait()
	})
}
func (s *PodHTTPService) Forget(cluster string) { s.pool.Forget(cluster) }

// Run consumes an already validated, authorized and prod-confirmed request.
// HTTP admission owns current feature/resource checks and the source audit.
func (s *PodHTTPService) Run(ctx context.Context, k *Kubectl, cluster string, v ValidatedPodHTTP) (PodHTTPResponse, error) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return PodHTTPResponse{}, core.Error{Kind: core.Upstream, Detail: "pod HTTP service closed"}
	}
	s.work.Add(1)
	s.mu.Unlock()
	defer s.work.Done()
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(s.ctx, cancel)
	defer stop()
	defer cancel()

	pods, err := ResolvePodHTTPPods(ctx, k, v.Namespace, v.Target)
	if err != nil {
		return PodHTTPResponse{}, err
	}
	lease := s.pool.Get(ctx, cluster, k)
	var gateway Gateway
	if lease != nil {
		gateway = lease
		defer lease.Close()
	}
	results := make([]PodHTTPResult, len(pods))
	ready := make([]chan PodHTTPResult, len(pods))
	start := func(i int) {
		ready[i] = make(chan PodHTTPResult, 1)
		go func() {
			ready[i] <- onePodHTTP(ctx, k, gateway, v, pods[i], func(ctx context.Context, k *Kubectl, v ValidatedPodHTTP, pod string) (RawResponse, error) {
				return forwardPodHTTPRequest(ctx, k, v, pod, s.forwardOptions)
			})
		}()
	}
	concurrency := max(1, min(v.Concurrency, int(PodHTTPMaxConcurrency)))
	for i := 0; i < min(concurrency, len(pods)); i++ {
		start(i)
	}
	// futures::StreamExt::buffered preserves order and only starts the next
	// future after the oldest buffered result is consumed, even if later ones
	// finished earlier. Each admitted worker is joined before returning.
	for i := range pods {
		results[i] = <-ready[i]
		if next := i + concurrency; next < len(pods) {
			start(next)
		}
	}
	allForwarded := true
	for _, result := range results {
		if result.Via != "port_forward" || result.Error != nil {
			allForwarded = false
			break
		}
	}
	if lease != nil && allForwarded {
		s.pool.Forget(cluster)
	}
	return PodHTTPResponse{Results: results, TargetName: v.Target.Name, Mutating: v.Mutating()}, nil
}

type podHTTPForward func(context.Context, *Kubectl, ValidatedPodHTTP, string) (RawResponse, error)

func onePodHTTP(ctx context.Context, k *Kubectl, gateway Gateway, v ValidatedPodHTTP, pod string, forward podHTTPForward) PodHTTPResult {
	started := time.Now()
	if gateway != nil {
		path := ProxyPath(ForwardTarget{Namespace: v.Namespace, Pod: pod, Port: v.Port}, v.Path)
		raw, err := gateway.Request(ctx, v.Method, path, v.Headers, v.Body, v.Timeout, PodHTTPMaxBody)
		if err == nil && !PodProxyRefused(uint16(raw.Status), raw.Body) {
			return podHTTPOutcome(pod, started, "proxy", raw, nil)
		}
		if err != nil && (strings.Contains(err.Error(), "timeout") || v.Mutating() && !PodProxyFailedBeforeSend(err.Error())) {
			return podHTTPOutcome(pod, started, "proxy", RawResponse{}, err)
		}
	}
	raw, err := forward(ctx, k, v, pod)
	return podHTTPOutcome(pod, started, "port_forward", raw, err)
}
func podHTTPOutcome(pod string, started time.Time, via string, raw RawResponse, err error) PodHTTPResult {
	result := PodHTTPResult{Pod: pod, DurationMS: uint64(time.Since(started) / time.Millisecond), Headers: map[string]string{}, Via: via}
	if err != nil {
		result.Error = optional(Redact(err.Error()))
		return result
	}
	for _, pair := range raw.Headers {
		result.Headers[pair[0]] = pair[1]
	}
	result.Headers = RedactPodHTTPHeaders(result.Headers)
	result.Status = optional(uint16(raw.Status))
	result.Body, result.BodyBase64, result.Truncated = EncodePodHTTPBody(raw.Body, raw.Truncated)
	return result
}
func forwardPodHTTPRequest(ctx context.Context, k *Kubectl, v ValidatedPodHTTP, pod string, options ForwardOptions) (RawResponse, error) {
	child, err := SpawnForward(ctx, k, ForwardTarget{Namespace: v.Namespace, Pod: pod, Port: v.Port}, options)
	if err != nil {
		return RawResponse{}, err
	}
	defer child.Close()
	ctx, cancel := context.WithTimeout(ctx, v.Timeout)
	defer cancel()
	origin := "http://127.0.0.1:" + strconv.Itoa(int(child.Port))
	parsed, err := whatwg.Parse(origin + v.Path)
	if err != nil {
		return RawResponse{}, core.Error{Kind: core.Upstream, Detail: "request: " + err.Error()}
	}
	req, err := http.NewRequestWithContext(ctx, v.Method, origin, bytes.NewReader(v.Body))
	if err != nil {
		return RawResponse{}, core.Error{Kind: core.Upstream, Detail: "request: " + err.Error()}
	}
	req.URL.Opaque = parsed.Pathname() + parsed.Search()
	req.Header["User-Agent"] = []string{""}
	for _, pair := range v.Headers {
		if !validProxyHeader(pair[0], pair[1]) {
			return RawResponse{}, core.Error{Kind: core.Upstream, Detail: "request: invalid HTTP header"}
		}
		req.Header.Add(pair[0], pair[1])
	}
	if _, present := req.Header["Accept"]; !present {
		req.Header.Set("Accept", "*/*")
	}
	raw, err := (&net.Dialer{}).DialContext(ctx, "tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(int(child.Port))))
	requestError := func(err error) error {
		if ctx.Err() == context.DeadlineExceeded {
			return core.Error{Kind: core.Upstream, Detail: "timeout"}
		}
		return core.Error{Kind: core.Upstream, Detail: "request: " + err.Error()}
	}
	if err != nil {
		return RawResponse{}, requestError(err)
	}
	stopped := make(chan struct{})
	stop := context.AfterFunc(ctx, func() { raw.Close(); close(stopped) })
	defer func() {
		if !stop() {
			<-stopped
		}
		raw.Close()
	}()
	input := &unixHTTPInput{wire: raw}
	conn := &unixHTTPConn{Conn: raw, input: input, reader: bufio.NewReader(input)}
	// The source constructs one no-proxy/no-redirect client per pod. A direct
	// single connection also cannot replay an ambiguously delivered mutation.
	if err = req.Write(raw); err != nil {
		return RawResponse{}, requestError(err)
	}
	var resp *http.Response
	for {
		resp, err = conn.readResponse(req)
		if err != nil {
			return RawResponse{}, requestError(err)
		}
		if resp.StatusCode < 100 || resp.StatusCode >= 200 || resp.StatusCode == 101 {
			break
		}
		resp.Body.Close()
	}
	defer func() { raw.Close(); resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, PodHTTPMaxBody+1))
	if err != nil {
		return RawResponse{}, core.Error{Kind: core.Upstream, Detail: "read body: " + err.Error()}
	}
	cut := len(body) > PodHTTPMaxBody
	if cut {
		body = body[:PodHTTPMaxBody]
	}
	headers := [][2]string{}
	for key, values := range resp.Header {
		for _, value := range values {
			headers = append(headers, [2]string{strings.ToLower(key), lossyUTF8([]byte(value))})
		}
	}
	return RawResponse{Status: resp.StatusCode, Headers: headers, Body: body, Truncated: cut}, nil
}
