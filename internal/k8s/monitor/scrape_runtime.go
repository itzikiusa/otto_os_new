package monitor

// Source: monitor/scrape.rs. All fetch paths return one ordered result per
// probe; a port-forward spawn failure is wrapped once for every probe.
import (
	"context"
	"errors"
	"fmt"
	whatwg "github.com/nlnwa/whatwg-url/url"
	"io"
	"net/http"
	"net/url"
	"otto/internal/core"
	"otto/internal/k8s"
	"strconv"
	"time"
)

type ProbeOutcome struct {
	Result ProbeResult
	Err    error
}

func PickTransportMulti(ctx context.Context, k *k8s.Kubectl, gw k8s.Gateway, want Transport, samples []ScrapeTarget, path string) (TransportUsed, bool) {
	switch want {
	case Proxy:
		return UsedProxy, true
	case PortForward:
		return UsedPortForward, true
	}
	verdicts := []SniffVerdict{}
	for _, sample := range samples[:min(len(samples), SniffTargets)] {
		p := ScrapeProxyPath(sample, path)
		var verdict SniffVerdict
		if gw != nil {
			r, e := gw.Request(ctx, "GET", p, nil, nil, 5*time.Second, MaxProbeBody)
			verdict = VerdictFromGateway(uint16(r.Status), k8s.LossyUTF8(r.Body), e)
		} else {
			_, e := k.RunTimeout(ctx, []string{"get", "--raw", p}, 5*time.Second)
			verdict = VerdictFromKubectl(e)
		}
		verdicts = append(verdicts, verdict)
		if verdict != Inconclusive {
			break
		}
	}
	return DecideTransport(verdicts)
}
func PickTransport(ctx context.Context, k *k8s.Kubectl, want Transport, sample ScrapeTarget, path string) TransportUsed {
	used, _ := PickTransportMulti(ctx, k, nil, want, []ScrapeTarget{sample}, path)
	return used
}
func PickTransportVia(ctx context.Context, k *k8s.Kubectl, gw k8s.Gateway, want Transport, sample ScrapeTarget, path string) TransportUsed {
	used, _ := PickTransportMulti(ctx, k, gw, want, []ScrapeTarget{sample}, path)
	return used
}
func probeProxyTimeout(p Probe) time.Duration {
	return time.Duration(max(p.TimeoutMS, 1000)+2000) * time.Millisecond
}
func fetchProbeProxy(ctx context.Context, k *k8s.Kubectl, target ScrapeTarget, p Probe) ProbeOutcome {
	started := time.Now()
	out, e := k.RunTimeoutCapped(ctx, []string{"get", "--raw", ScrapeProxyPath(target, p.Path)}, probeProxyTimeout(p), MaxProbeBody)
	if e != nil {
		return ProbeOutcome{Err: e}
	}
	return ProbeOutcome{Result: ProbeResult{Probe: p.Name, Status: 200, Body: CutBodyAtCharBoundary(out.Stdout, MaxProbeBody), MS: uint64(time.Since(started) / time.Millisecond)}}
}
func fetchProbeGateway(ctx context.Context, gw k8s.Gateway, target ScrapeTarget, p Probe) ProbeOutcome {
	started := time.Now()
	r, e := gw.Request(ctx, "GET", ScrapeProxyPath(target, p.Path), nil, nil, probeProxyTimeout(p), MaxProbeBody)
	if e != nil {
		return ProbeOutcome{Err: e}
	}
	if r.Status < 200 || r.Status >= 300 {
		return ProbeOutcome{Err: core.Error{Kind: core.Upstream, Detail: fmt.Sprintf("HTTP %d", r.Status)}}
	}
	return ProbeOutcome{Result: ProbeResult{Probe: p.Name, Status: uint16(r.Status), Body: k8s.LossyUTF8(r.Body), MS: uint64(time.Since(started) / time.Millisecond)}}
}

// ReadProbeBody buffers at most cap+1 raw bytes, decodes lossily, then caps the
// resulting UTF-8 string at a character boundary (source S6-09/Int-5-02).
func ReadProbeBody(reader io.Reader, cap int) (string, error) {
	cap = max(cap, 0)
	buf := make([]byte, 0, min(cap+1, 32*1024))
	chunk := make([]byte, min(cap+1, 32*1024))
	for len(buf) <= cap {
		room := cap + 1 - len(buf)
		n, e := reader.Read(chunk[:min(room, len(chunk))])
		buf = append(buf, chunk[:n]...)
		if len(buf) > cap {
			break
		}
		if e != nil {
			if e != io.EOF {
				return "", e
			}
			break
		}
	}
	if len(buf) > cap {
		buf = buf[:cap]
	}
	return CutBodyAtCharBoundary(k8s.LossyUTF8(buf), cap), nil
}
func newProbeClient() *http.Client {
	transport := &http.Transport{Proxy: nil, DisableCompression: true, MaxIdleConnsPerHost: int(^uint(0) >> 1), IdleConnTimeout: 90 * time.Second}
	return &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// probeGET handles source GET redirects explicitly so WHATWG URL references
// (including literal percent escapes) reach net/http without RFC3986 rejection.
// No proxy, extra host fence, compression, user-agent or synthetic success.
func probeGET(ctx context.Context, client *http.Client, raw string) (*http.Response, error, bool) {
	parsed, e := whatwg.Parse(raw)
	if e != nil {
		return nil, e, false
	}
	referer := ""
	for redirects := 0; ; {
		canonical := parsed.Href(false)
		origin := parsed.Protocol() + "//" + parsed.Host()
		req, e := http.NewRequestWithContext(ctx, "GET", origin, nil)
		if e != nil {
			return nil, e, false
		}
		req.URL.Opaque = parsed.Pathname() + parsed.Search()
		req.Header["User-Agent"] = []string{""}
		req.Header.Set("Accept", "*/*")
		if referer != "" {
			req.Header.Set("Referer", referer)
		}
		response, e := client.Do(req)
		if e != nil {
			return nil, e, true
		}
		status := response.StatusCode
		location := response.Header.Get("Location")
		if location == "" || !(status == 301 || status == 302 || status == 303 || status == 307 || status == 308) {
			return response, nil, false
		}
		next, e := whatwg.ParseRef(canonical, location)
		if e != nil {
			return response, nil, false
		}
		if next.Protocol() != "http:" && next.Protocol() != "https:" {
			response.Body.Close()
			return nil, errors.New("redirect to unsupported URL scheme"), false
		}
		redirects++
		if redirects >= 10 {
			response.Body.Close()
			return nil, errors.New("too many redirects"), false
		}
		referer = ""
		if !(parsed.Protocol() == "https:" && next.Protocol() == "http:") {
			if u, e := url.Parse(canonical); e == nil {
				u.User = nil
				u.Fragment = ""
				referer = u.String()
			}
		}
		response.Body.Close()
		parsed = next
	}
}
func getProbeRequests(ctx context.Context, client *http.Client, local uint16, probes []Probe) ([]ProbeOutcome, bool) {
	out := make([]ProbeOutcome, 0, len(probes))
	connectFailures := 0
	for _, p := range probes {
		started := time.Now()
		deadline, cancel := context.WithTimeout(ctx, time.Duration(p.TimeoutMS)*time.Millisecond)
		response, e, broken := probeGET(deadline, client, "http://127.0.0.1:"+strconv.Itoa(int(local))+p.Path)
		if e != nil {
			if broken {
				connectFailures++
			}
			detail := e.Error()
			var netErr interface{ Timeout() bool }
			if errors.Is(deadline.Err(), context.DeadlineExceeded) || errors.As(e, &netErr) && netErr.Timeout() {
				detail = "timeout"
			}
			out = append(out, ProbeOutcome{Err: core.Error{Kind: core.Upstream, Detail: p.Name + ": " + detail}})
			cancel()
			continue
		}
		body, e := ReadProbeBody(response.Body, MaxProbeBody)
		response.Body.Close()
		if e != nil {
			out = append(out, ProbeOutcome{Err: core.Error{Kind: core.Upstream, Detail: p.Name + ": read body: " + e.Error()}})
		} else {
			out = append(out, ProbeOutcome{Result: ProbeResult{Probe: p.Name, Status: uint16(response.StatusCode), Body: body, MS: uint64(time.Since(started) / time.Millisecond)}})
		}
		cancel()
	}
	return out, len(probes) > 0 && connectFailures == len(probes)
}
func fetchForwardWith(ctx context.Context, client *http.Client, k *k8s.Kubectl, target ScrapeTarget, probes []Probe, options k8s.ForwardOptions) ([]ProbeOutcome, error) {
	child, e := k8s.SpawnForward(ctx, k, k8s.ForwardTarget{Namespace: target.Namespace, Pod: target.Pod, Port: target.Port}, options)
	if e != nil {
		return nil, e
	}
	defer child.Close()
	out, _ := getProbeRequests(ctx, client, child.Port, probes)
	return out, nil
}
func Fetch(ctx context.Context, k *k8s.Kubectl, used TransportUsed, target ScrapeTarget, probes []Probe, options k8s.ForwardOptions) []ProbeOutcome {
	return FetchVia(ctx, k, nil, used, target, probes, options)
}
func FetchVia(ctx context.Context, k *k8s.Kubectl, gw k8s.Gateway, used TransportUsed, target ScrapeTarget, probes []Probe, options k8s.ForwardOptions) []ProbeOutcome {
	if used == UsedProxy {
		out := make([]ProbeOutcome, 0, len(probes))
		for _, p := range probes {
			if gw != nil {
				out = append(out, fetchProbeGateway(ctx, gw, target, p))
			} else {
				out = append(out, fetchProbeProxy(ctx, k, target, p))
			}
		}
		return out
	}
	client := newProbeClient()
	defer client.CloseIdleConnections()
	out, e := fetchForwardWith(ctx, client, k, target, probes, options)
	if e == nil {
		return out
	}
	out = make([]ProbeOutcome, len(probes))
	for i := range out {
		out[i].Err = core.Error{Kind: core.Upstream, Detail: e.Error()}
	}
	return out
}
