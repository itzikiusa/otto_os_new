package monitor

// Source: monitor/scrape.rs transport decisions, target grouping and UTF-8 cap.
import (
	"errors"
	"otto/internal/core"
	"otto/internal/k8s"
	"strings"
	"unicode/utf8"
)

type TransportUsed string

const (
	UsedProxy       TransportUsed = "proxy"
	UsedPortForward TransportUsed = "port_forward"
)

type ScrapeTarget struct {
	Namespace, Pod string
	Port           uint16
}
type ProbeResult struct {
	Probe  string `json:"probe"`
	Status uint16 `json:"status"`
	Body   string `json:"body"`
	MS     uint64 `json:"ms"`
}

const SniffTargets = 3
const MaxProbeBody = 8 * 1024 * 1024

type SniffVerdict uint8

const (
	ProxyWorks SniffVerdict = iota
	APIDenied
	Inconclusive
)

func ScrapeProxyPath(t ScrapeTarget, path string) string {
	return k8s.ProxyPath(k8s.ForwardTarget{Namespace: t.Namespace, Pod: t.Pod, Port: t.Port}, path)
}
func k8sStatusReason(body string) *string {
	t := strings.TrimSpace(body)
	if !strings.HasPrefix(t, "{") || !strings.Contains(t, `"Status"`) {
		return nil
	}
	v, e := decodeValue([]byte(t))
	if e != nil {
		return nil
	}
	kind, _ := rowString(v, "kind")
	if kind != "Status" {
		return nil
	}
	reason, _ := rowString(v, "reason")
	return &reason
}
func VerdictFromGateway(status uint16, body string, err error) SniffVerdict {
	if err != nil {
		m := asciiLower(err.Error())
		if strings.Contains(m, "timeout") || strings.Contains(m, "timed out") {
			return Inconclusive
		}
		return APIDenied
	}
	if status >= 200 && status < 300 {
		return ProxyWorks
	}
	reason := k8sStatusReason(body)
	if reason == nil {
		return ProxyWorks
	}
	if *reason == "Forbidden" || *reason == "Unauthorized" {
		return APIDenied
	}
	return Inconclusive
}
func VerdictFromKubectl(err error) SniffVerdict {
	if err == nil {
		return ProxyWorks
	}
	var e core.Error
	if errors.As(err, &e) && e.Kind == core.Forbidden || k8s.IsCredentialsRejected(err) {
		return APIDenied
	}
	if errors.As(err, &e) && e.Kind == core.NotFound && strings.Contains(e.Detail, "could not find the requested resource") {
		return ProxyWorks
	}
	return Inconclusive
}
func DecideTransport(verdicts []SniffVerdict) (TransportUsed, bool) {
	for _, v := range verdicts {
		switch v {
		case ProxyWorks:
			return UsedProxy, true
		case APIDenied:
			return UsedPortForward, true
		}
	}
	return UsedProxy, false
}

// Targets are value objects; the returned slice is independently owned.
func SniffSample[T any](targets []T) []T {
	n := len(targets)
	if n <= SniffTargets {
		return append([]T{}, targets...)
	}
	return []T{targets[0], targets[n/2], targets[n-1]}
}
func cloneProbe(p Probe) Probe {
	if p.Port != nil {
		v := *p.Port
		p.Port = &v
	}
	p.Include = append([]string{}, p.Include...)
	p.Exclude = append([]string{}, p.Exclude...)
	p.Mappings = append([]Mapping{}, p.Mappings...)
	for i := range p.Mappings {
		if p.Mappings[i].Metric != nil {
			v := *p.Mappings[i].Metric
			p.Mappings[i].Metric = &v
		}
		if p.Mappings[i].Label != nil {
			v := *p.Mappings[i].Label
			p.Mappings[i].Label = &v
		}
	}
	return p
}
func GroupByPort(probes []Probe, defaultPort *uint16) (map[uint16][]Probe, []string) {
	grouped := map[uint16][]Probe{}
	unresolved := []string{}
	for _, p := range probes {
		port := p.Port
		if port == nil {
			port = defaultPort
		}
		if port == nil {
			unresolved = append(unresolved, p.Name)
		} else {
			grouped[*port] = append(grouped[*port], cloneProbe(p))
		}
	}
	return grouped, unresolved
}
func CutBodyAtCharBoundary(body string, cap int) string {
	cap = max(cap, 0)
	if len(body) <= cap {
		return body
	}
	for cap > 0 && !utf8.RuneStart(body[cap]) {
		cap--
	}
	return body[:cap]
}
