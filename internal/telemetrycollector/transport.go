package telemetrycollector

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"otto/internal/serdejson"
	"otto/internal/telemetry"
	"strings"
	"time"
)

// The endpoint belongs to the managed loopback collector, never an external
// destination. This leaf does not discover/start that collector or claim ready.
func localClient(endpoint string) (*http.Client, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "http" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Path != "" {
		return nil, errors.New("telemetry collector requires loopback HTTP endpoint")
	}
	ip := net.ParseIP(u.Hostname())
	if ip == nil || !ip.IsLoopback() {
		return nil, errors.New("telemetry collector requires loopback HTTP endpoint")
	}
	return &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{Proxy: nil}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, nil
}
func sendOTLP(ctx context.Context, client *http.Client, endpoint, signal string, body any) error {
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", endpoint+"/v1/"+signal, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	response, err := client.Do(req)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return fmt.Errorf("telemetry collector HTTP status %d", response.StatusCode)
	}
	reply, err := io.ReadAll(response.Body)
	if err != nil {
		return err
	}
	if len(reply) == 0 {
		return nil
	}
	if _, err := serdejson.ParseValue(reply); err != nil {
		return err
	}
	var v map[string]json.RawMessage
	if err := json.Unmarshal(reply, &v); err != nil {
		return nil
	}
	var partial map[string]any
	d := json.NewDecoder(bytes.NewReader(v["partialSuccess"]))
	d.UseNumber()
	if d.Decode(&partial) != nil {
		return nil
	}
	for _, v := range partial {
		switch x := v.(type) {
		case string:
			if x != "" && x != "0" {
				return errors.New("collector rejected telemetry records")
			}
		case json.Number:
			n, err := serdejson.NormalizeNumber(x.String())
			if err == nil {
				var value uint64
				_, e := fmt.Sscan(n.String(), &value)
				if e == nil && value > 0 && !strings.ContainsAny(n.String(), ".eE-") {
					return errors.New("collector rejected telemetry records")
				}
			}
		}
	}
	return nil
}
func (s *Service) sendRetry(ctx context.Context, client *http.Client, endpoint, signal string, body any) error {
	delay := 250 * time.Millisecond
	for attempt := 1; ; attempt++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !s.Enabled() {
			return errors.New("telemetry export canceled by opt-out")
		}
		err := sendOTLP(ctx, client, endpoint, signal, body)
		if err == nil {
			return nil
		}
		if attempt >= 3 || !s.Enabled() || ctx.Err() != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return err
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
		delay *= 4
	}
}
func (s *Service) requeue(spans []queuedSpan, originConsent uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || !s.config.Enabled || s.consentEpoch != originConsent {
		s.dropped += uint64(len(spans))
		return
	}
	for i := len(spans) - 1; i >= 0; i-- {
		if len(s.queue) >= queueLimit {
			s.dropped++
			continue
		}
		s.queue = append([]queuedSpan{spans[i]}, s.queue...)
	}
}

type pendingPoints struct {
	s            *Service
	points       []telemetry.ResourcePoint
	sent         int
	consentEpoch uint64
}

func (s *Service) takePoints() *pendingPoints {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := &pendingPoints{s: s, consentEpoch: s.consentEpoch}
	for _, k := range s.points.keys() {
		p.points = append(p.points, s.points.points[k])
	}
	s.points = newPointBuffer()
	return p
}
func (p *pendingPoints) finish() {
	p.s.mu.Lock()
	defer p.s.mu.Unlock()
	// Consent revocation permanently discards old pending data, even if a later
	// enable has started. Ordinary enabled configuration changes still requeue.
	if p.s.closed || !p.s.config.Enabled || p.s.consentEpoch != p.consentEpoch {
		return
	}
	for _, point := range p.points[p.sent:] {
		before := p.s.points.dropped
		p.s.points.merge(point)
		p.s.dropped += p.s.points.dropped - before
	}
}

// exportBuffered reports OTLP-accepted spans only. Exported is updated solely by
// a later real collector drain/counter settlement, not by HTTP acknowledgments.
func (s *Service) exportBuffered(ctx context.Context, endpoint string) (accepted uint64, err error) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return 0, errors.New("telemetry collector closed")
	}
	s.jobs.Add(1)
	epoch := s.epoch
	s.mu.Unlock()
	defer s.endJob()
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(epoch, cancel)
	defer stop()
	defer cancel()
	s.exportMu.Lock()
	defer s.exportMu.Unlock()
	if err := epoch.Err(); err != nil {
		return 0, err
	}
	client, err := localClient(endpoint)
	if err != nil {
		return 0, err
	}
	defer client.CloseIdleConnections()
	for {
		s.mu.Lock()
		originConsent := s.consentEpoch
		count := min(len(s.queue), batchLimit)
		batch := s.queue[:count:count]
		s.queue = s.queue[count:]
		s.mu.Unlock()
		if len(batch) == 0 {
			break
		}
		spans := make([]telemetry.SpanRecord, 0, len(batch))
		var pagePaints []telemetry.SpanRecord
		var workflowRuns, redisQueries []telemetry.SpanRecord
		hasError := false
		for _, recorded := range batch {
			spans = append(spans, recorded.span)
			hasError = hasError || recorded.span.Status == "error"
			if recorded.pagePaint {
				pagePaints = append(pagePaints, recorded.span)
			}
			switch recorded.operation {
			case measuredWorkflowRun:
				workflowRuns = append(workflowRuns, recorded.span)
			case measuredRedisQuery:
				redisQueries = append(redisQueries, recorded.span)
			}
		}
		err = s.sendRetry(ctx, client, endpoint, "traces", otlpTraces(spans))
		if err != nil {
			if ctx.Err() != nil {
				s.mu.Lock()
				s.dropped += uint64(len(spans))
				s.mu.Unlock()
			} else {
				s.requeue(batch, originConsent)
			}
			return accepted, err
		}
		accepted += uint64(len(spans))
		if hasError {
			_ = s.sendRetry(ctx, client, endpoint, "logs", otlpErrors(spans))
		}
		if len(pagePaints) > 0 {
			s.exportPagePaints(ctx, epoch, client, endpoint, pagePaints)
		}
		if len(workflowRuns) > 0 {
			s.exportOperationMetrics(ctx, epoch, client, endpoint, originConsent, workflowRuns, &s.workflowMetricWindow, workflowRunHistogram)
		}
		if len(redisQueries) > 0 {
			s.exportOperationMetrics(ctx, epoch, client, endpoint, originConsent, redisQueries, &s.redisMetricWindow, redisQueryHistogram)
		}
	}
	points := s.takePoints()
	defer points.finish()
	for points.sent < len(points.points) {
		end := min(points.sent+1024, len(points.points))
		if err = s.sendRetry(ctx, client, endpoint, "metrics", otlpMetrics(points.points[points.sent:end])); err != nil {
			return accepted, err
		}
		points.sent = end
	}
	for {
		s.mu.Lock()
		if len(s.logs) == 0 {
			s.mu.Unlock()
			break
		}
		body := s.logs[0]
		s.logs = s.logs[1:]
		s.mu.Unlock()
		if err = s.sendRetry(ctx, client, endpoint, "logs", body); err != nil {
			s.mu.Lock()
			if ctx.Err() != nil {
				s.dropped++
			} else {
				s.logs = append([]any{body}, s.logs...)
			}
			s.mu.Unlock()
			return accepted, err
		}
	}
	return accepted, nil
}

func (s *Service) exportPagePaints(ctx, epoch context.Context, client *http.Client, endpoint string, spans []telemetry.SpanRecord) {
	for _, signal := range []struct {
		name   string
		encode func([]telemetry.SpanRecord) map[string]any
	}{{"metrics", otlpPagePaintMetrics}, {"logs", otlpPagePaintLogs}} {
		if !s.exportDerivedSignal(ctx, epoch, client, endpoint, signal.name, len(spans), func() any {
			return signal.encode(spans)
		}) {
			return
		}
	}
}

func (s *Service) exportOperationMetrics(ctx, epoch context.Context, client *http.Client, endpoint string, consent uint64, spans []telemetry.SpanRecord, window *workflowMetricWindow, instrument operationHistogram) {
	// Make consent cancellation a direct parent of the wire request. Caller
	// cancellation also stops the request through the original export context.
	signalCtx, cancel := context.WithCancel(epoch)
	stop := context.AfterFunc(ctx, cancel)
	defer stop()
	defer cancel()
	if ctx.Err() != nil {
		return
	}
	s.exportDerivedSignal(signalCtx, epoch, client, endpoint, "metrics", len(spans), func() any {
		start, end := window.advance(consent, s.workerClock.Now().UnixNano(), spans)
		return otlpOperationMetrics(spans, start, end, instrument)
	})
}

func (s *Service) exportDerivedSignal(ctx, epoch context.Context, client *http.Client, endpoint, signal string, records int, body func() any) bool {
	if epoch.Err() != nil || ctx.Err() != nil || !s.Enabled() {
		return false
	}
	// A partial or lost acknowledgment cannot safely replay a delta or a
	// lifecycle log. Trace and existing error-log retries are separate.
	if err := sendOTLP(ctx, client, endpoint, signal, body()); err != nil {
		s.mu.Lock()
		if !s.closed && s.config.Enabled && s.epoch == epoch && ctx.Err() == nil {
			s.dropped += uint64(records)
		}
		s.mu.Unlock()
	}
	return true
}
