package monitor

// Source: monitor/collector.rs namespace_events and namespace_metrics. A
// successful gateway response with invalid JSON is an error, not CLI fallback;
// metrics 401/403 also stop fallback so credential rejection stays distinct.
import (
	"context"
	"fmt"
	"otto/internal/chronotime"
	"otto/internal/k8s"
	"time"
)

func eventList(body string, since *chronotime.Time, keepVersion bool) (NamespaceEvents, error) {
	list, e := k8s.ParseJSON(body)
	if e != nil {
		return NamespaceEvents{}, e
	}
	var rv *string
	if keepVersion {
		if v := k8s.JSONStringAt(list, "/metadata/resourceVersion"); v != nil && *v != "" {
			rv = v
		}
	}
	return NamespaceEvents{ParseEventHints(list, since), rv}, nil
}
func NamespaceEventHints(ctx context.Context, k *k8s.Kubectl, gw k8s.Gateway, namespace string, rv *string, since *chronotime.Time) (NamespaceEvents, error) {
	if gw != nil && rv != nil {
		path := fmt.Sprintf("/api/v1/namespaces/%s/events?watch=1&resourceVersion=%s&timeoutSeconds=%d&allowWatchBookmarks=false", namespace, *rv, eventsWatchSeconds)
		if r, e := gw.Request(ctx, "GET", path, nil, nil, (eventsWatchSeconds+5)*time.Second, 32*1024*1024); e == nil && r.Status == 200 {
			if parsed, ok := ParseEventWatch(k8s.LossyUTF8(r.Body), since); ok {
				if parsed.ResourceVersion == nil {
					v := *rv
					parsed.ResourceVersion = &v
				}
				return parsed, nil
			}
		}
	}
	if gw != nil {
		if r, e := gw.Request(ctx, "GET", "/api/v1/namespaces/"+namespace+"/events", nil, nil, 30*time.Second, 256*1024*1024); e == nil && r.Status == 200 {
			return eventList(k8s.LossyUTF8(r.Body), since, true)
		}
	}
	out, e := k.Run(ctx, "get", "events", "-n", namespace, "-o", "json")
	if e != nil {
		return NamespaceEvents{}, e
	}
	return eventList(out.Stdout, since, false)
}
func NamespaceMetrics(ctx context.Context, k *k8s.Kubectl, gw k8s.Gateway, namespace string) ([]k8s.PodMetrics, error) {
	path := "/apis/metrics.k8s.io/v1beta1/namespaces/" + namespace + "/pods"
	if gw != nil {
		if r, e := gw.Request(ctx, "GET", path, nil, nil, 30*time.Second, 64*1024*1024); e == nil {
			if r.Status == 200 {
				list, e := k8s.ParseJSON(k8s.LossyUTF8(r.Body))
				if e != nil {
					return nil, e
				}
				return k8s.ParsePodMetrics(list), nil
			}
			if e := metricsDenial(uint16(r.Status)); e != nil {
				return nil, e
			}
		}
	}
	out, e := k.Run(ctx, "get", "--raw", path)
	if e != nil {
		return nil, e
	}
	list, e := k8s.ParseJSON(out.Stdout)
	if e != nil {
		return nil, e
	}
	return k8s.ParsePodMetrics(list), nil
}
