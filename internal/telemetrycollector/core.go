// Package telemetrycollector contains the bounded, consent-controlled collector
// core. Native/process startup and daemon composition are separate integration gates.
package telemetrycollector

import (
	"fmt"
	"math"
	"otto/internal/telemetry"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	queueLimit = 4096
	batchLimit = 512
	pointLimit = 4096
	logLimit   = 256
)

func flushDecision(hasData, requested bool, sinceLast *time.Duration, queued int) (bool, bool) {
	wake := requested || queued >= queueLimit*3/4 || sinceLast == nil || *sinceLast >= 30*time.Minute
	due := hasData && (requested || queued >= queueLimit/2 || sinceLast == nil || *sinceLast >= 5*time.Minute)
	return due, wake
}

type pointKey struct {
	minute  int64
	process string
}
type pointBuffer struct {
	points  map[pointKey]telemetry.ResourcePoint
	dropped uint64
}

func newPointBuffer() *pointBuffer {
	return &pointBuffer{points: make(map[pointKey]telemetry.ResourcePoint)}
}
func maxOptional(a, b *float64) *float64 {
	if a == nil && b == nil {
		return nil
	}
	var n float64
	if a == nil {
		n = *b
	} else if b == nil {
		n = *a
	} else if math.IsNaN(*a) {
		n = *b
	} else if math.IsNaN(*b) {
		n = *a
	} else {
		n = math.Max(*a, *b)
	}
	return &n
}
func (b *pointBuffer) merge(p telemetry.ResourcePoint) {
	minute := p.Timestamp - p.Timestamp%60
	if p.Timestamp%60 < 0 {
		minute -= 60
	}
	k := pointKey{minute, p.Process}
	old := b.points[k]
	old.Timestamp = minute
	old.Process = p.Process
	old.CPUPercent = maxOptional(old.CPUPercent, p.CPUPercent)
	old.RSSMB = maxOptional(old.RSSMB, p.RSSMB)
	old.HostLoad = maxOptional(old.HostLoad, p.HostLoad)
	b.points[k] = old
	for len(b.points) > pointLimit {
		keys := b.keys()
		delete(b.points, keys[0])
		b.dropped++
	}
}
func (b *pointBuffer) keys() []pointKey {
	keys := make([]pointKey, 0, len(b.points))
	for k := range b.points {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].minute != keys[j].minute {
			return keys[i].minute < keys[j].minute
		}
		return keys[i].process < keys[j].process
	})
	return keys
}

type exporterStats struct{ SendFailed, QueueSize, SentSpans, FailedSpans uint64 }

func floatU64(v float64) uint64 {
	if math.IsNaN(v) || v <= 0 {
		return 0
	}
	if v >= float64(^uint64(0)) {
		return ^uint64(0)
	}
	return uint64(v)
}
func parseExporterStats(text string) *exporterStats {
	stats := new(exporterStats)
	seen := false
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, "#") {
			continue
		}
		name := strings.FieldsFunc(line, func(r rune) bool { return r == '{' || r == ' ' })
		if len(name) == 0 {
			continue
		}
		last := strings.LastIndexByte(line, ' ')
		value := line
		if last >= 0 {
			value = line[last+1:]
		}
		n, e := strconv.ParseFloat(value, 64)
		if e != nil || math.IsNaN(n) || math.IsInf(n, 0) || n < 0 {
			continue
		}
		v := floatU64(n)
		switch {
		case strings.HasPrefix(name[0], "otelcol_exporter_send_failed_"):
			stats.SendFailed += v
			if strings.HasPrefix(name[0], "otelcol_exporter_send_failed_spans") {
				stats.FailedSpans += v
			}
			seen = true
		case strings.HasPrefix(name[0], "otelcol_exporter_sent_spans"):
			stats.SentSpans += v
			seen = true
		case name[0] == "otelcol_exporter_queue_size":
			stats.QueueSize += v
			seen = true
		}
	}
	if !seen {
		return nil
	}
	return stats
}

type settlement struct {
	Exported, Failed uint64
	Error            *string
}

func settle(s *exporterStats, accepted uint64) settlement {
	failure := func(exported, failed uint64, message string) settlement {
		return settlement{exported, failed, &message}
	}
	if s == nil {
		return failure(0, accepted, "Telemetry collector stopped before confirming its export; buffered records may be lost. See telemetry/collector.log.")
	}
	if s.QueueSize > 0 {
		return failure(0, s.SendFailed+s.QueueSize, fmt.Sprintf("Collector stopped with %d telemetry records still queued for ClickHouse (slow or waking engine); see telemetry/collector.log.", s.QueueSize))
	}
	if s.SentSpans+s.FailedSpans < accepted {
		sent := min(s.SentSpans, accepted)
		return failure(sent, accepted-sent, fmt.Sprintf("Collector stopped with %d telemetry records still being retried against ClickHouse; see telemetry/collector.log.", accepted-s.SentSpans-s.FailedSpans))
	}
	if s.SendFailed > 0 {
		return failure(accepted-min(accepted, s.SendFailed), s.SendFailed, fmt.Sprintf("Collector could not write %d telemetry records to ClickHouse; see telemetry/collector.log.", s.SendFailed))
	}
	return settlement{Exported: accepted}
}
func drained(s exporterStats, accepted uint64) bool {
	return s.QueueSize == 0 && s.SentSpans+s.FailedSpans >= accepted
}
