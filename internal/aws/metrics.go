package aws

import (
	"context"
	"encoding/json"
	"os"
	"otto/internal/aws/metrics"
	"otto/internal/chronotime"
	"otto/internal/core"
	"strings"
	"syscall"
	"time"
)

const MetricsCacheTTL = 30 * time.Second

type metricEntry struct {
	at       time.Time
	response metrics.Response
}

func cloneMetricResponse(v metrics.Response) metrics.Response {
	clone := func(p *float64) *float64 {
		if p == nil {
			return nil
		}
		v := *p
		return &v
	}
	v.Series = append([]metrics.Series{}, v.Series...)
	for i := range v.Series {
		s := &v.Series[i]
		s.Points = append([]metrics.Point{}, s.Points...)
		for j := range s.Points {
			s.Points[j].V = clone(s.Points[j].V)
		}
		s.Current = clone(s.Current)
		s.Min = clone(s.Min)
		s.Max = clone(s.Max)
		s.Sum = clone(s.Sum)
		s.Avg = clone(s.Avg)
	}
	return v
}
func (s *Service) GetMetrics(ctx context.Context, a AccountRow, q metrics.Query) (metrics.Response, error) {
	ns, rangeValue, e := metrics.Resolve(q)
	if e != nil {
		return metrics.Response{}, e
	}
	region := trimmed(q.Region)
	regionKey := ""
	if region != nil {
		regionKey = *region
	}
	instanceType := ""
	if q.InstanceType != nil {
		instanceType = *q.InstanceType
	}
	key := strings.Join([]string{a.ID, regionKey, q.Namespace, q.DimValue, rangeValue.String(), instanceType}, "|")
	s.mu.Lock()
	cached, ok := s.metricCache[key]
	s.mu.Unlock()
	if ok && time.Since(cached.at) < MetricsCacheTTL {
		return cloneMetricResponse(cached.response), nil
	}
	period := metrics.PeriodFor(rangeValue)
	end := metrics.Align(chronotime.Now(), period)
	start, e := end.CheckedAdd(rangeValue.Duration().Neg())
	if e != nil {
		return metrics.Response{}, internal(e)
	}
	defs := metrics.Catalog(ns, q.InstanceType)
	document := metrics.BuildQueries(ns, defs, q.DimValue, period)
	dir, e := OwnedDir(s.dataDir, "tmp")
	if e != nil {
		return metrics.Response{}, e
	}
	path, e := OwnedFile(dir, core.NewID(), "json")
	if e != nil {
		return metrics.Response{}, e
	}
	if strings.Contains(path, "..") {
		return metrics.Response{}, core.Error{Kind: core.Internal, Detail: "scratch path contains '..'"}
	}
	b, e := json.Marshal(document)
	if e != nil {
		return metrics.Response{}, internal(e)
	}
	file, e := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if e != nil {
		return metrics.Response{}, core.Error{Kind: core.Internal, Detail: "write metric queries: " + e.Error()}
	}
	defer syscall.Unlink(path)
	_, e = file.Write(b)
	closeErr := file.Close()
	if e == nil {
		e = closeErr
	}
	if e != nil {
		return metrics.Response{}, core.Error{Kind: core.Internal, Detail: "write metric queries: " + e.Error()}
	}
	v, e := s.RunJSON(ctx, a, region, metrics.CommandArgs(path, start, end))
	if e != nil {
		return metrics.Response{}, e
	}
	response := metrics.Response{Namespace: ns.String(), DimName: ns.Dimension(), DimValue: q.DimValue, Range: rangeValue, PeriodSeconds: period, Start: start, End: end, Series: metrics.ParseResults(v, defs, start, end, period)}
	s.mu.Lock()
	for k, entry := range s.metricCache {
		if time.Since(entry.at) >= MetricsCacheTTL {
			delete(s.metricCache, k)
		}
	}
	s.metricCache[key] = metricEntry{time.Now(), cloneMetricResponse(response)}
	s.mu.Unlock()
	return response, nil
}
