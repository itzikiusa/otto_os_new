package transcript

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	GrokProvider              = "grok"
	CostUSDTicksPerUSD uint64 = 10000000000
)

type GrokFallback struct {
	SessionID, ProjectPath string
	DefaultModel           *string
}
type GrokDelta struct {
	SessionID, ProjectPath                                     string
	EventID                                                    *string
	DedupeKey, Model                                           string
	Input, Output, CacheRead, CacheWrite, Reasoning, CostTicks uint64
	TimestampMS                                                *int64
	DurationMS                                                 *uint64
}

func (d GrokDelta) CostUSD() *float64 {
	if d.CostTicks == 0 {
		return nil
	}
	v := float64(d.CostTicks) / float64(CostUSDTicksPerUSD)
	return &v
}
func (d GrokDelta) TimestampRFC3339() *string {
	if d.TimestampMS == nil {
		return nil
	}
	v := FormatRFC3339Millis(*d.TimestampMS)
	return &v
}
func (d GrokDelta) ParsedUsage() ParsedUsage {
	return ParsedUsage{Model: d.Model, Input: d.Input, Output: d.Output, CacheRead: d.CacheRead, CacheWrite: d.CacheWrite}
}
func ParseGrokTurnCompletedLine(line string, fallback GrokFallback) []GrokDelta {
	out := []GrokDelta{}
	v, err := decodeSourceValue([]byte(strings.TrimSpace(line)))
	if err != nil {
		return out
	}
	params, ok := at(v, "params").(map[string]any)
	if !ok {
		return out
	}
	update, ok := at(params, "update").(map[string]any)
	if !ok || text(at(update, "sessionUpdate")) != "turn_completed" {
		return out
	}
	usage, ok := at(update, "usage").(map[string]any)
	if !ok {
		return out
	}
	meta, ok := at(params, "_meta").(map[string]any)
	if !ok {
		meta, _ = at(v, "_meta").(map[string]any)
	}
	eventID := nonEmptyString(at(meta, "eventId"))
	stamp := resolveGrokTimestamp(at(v, "timestamp"), meta)
	session := nonEmptyString(at(params, "sessionId"))
	if session == nil {
		s := fallback.SessionID
		if s == "" {
			s = "unknown"
		}
		session = &s
	}
	project := fallback.ProjectPath
	if project == "" {
		project = "unknown"
	}
	turnDuration := grokUint(at(usage, "apiDurationMs"))
	type modelRow struct {
		model string
		value any
	}
	rows := []modelRow{}
	if models, ok := at(usage, "modelUsage").(map[string]any); ok && len(models) > 0 {
		for _, model := range sortedKeys(models) {
			if _, ok := models[model].(map[string]any); ok {
				rows = append(rows, modelRow{model, models[model]})
			}
		}
	} else {
		model := "unknown"
		if fallback.DefaultModel != nil && *fallback.DefaultModel != "" {
			model = *fallback.DefaultModel
		}
		rows = append(rows, modelRow{model, usage})
	}
	for _, row := range rows {
		inputTotal := grokUint(at(row.value, "inputTokens"))
		cacheRead := min(grokUint(at(row.value, "cachedReadTokens")), inputTotal)
		uncached := inputTotal - cacheRead
		cacheWrite := min(grokUint(at(row.value, "cacheCreationTokens")), uncached)
		input := uncached - cacheWrite
		output, reasoning := grokUint(at(row.value, "outputTokens")), grokUint(at(row.value, "reasoningTokens"))
		if input == 0 && cacheRead == 0 && cacheWrite == 0 && output == 0 && reasoning == 0 {
			continue
		}
		duration := grokUint(at(row.value, "apiDurationMs"))
		if duration == 0 {
			duration = turnDuration
		}
		var stampPtr *int64
		if stamp > 0 {
			stampPtr = copyPtr(&stamp)
		}
		var durationPtr *uint64
		if duration > 0 {
			durationPtr = &duration
		}
		key := fmt.Sprintf("%s|%d|%s|%d|%d|%d|%d|%d", *session, stamp, row.model, input, output, cacheRead, cacheWrite, reasoning)
		if eventID != nil {
			key = *eventID + "|" + row.model
		}
		out = append(out, GrokDelta{SessionID: *session, ProjectPath: project, EventID: copyPtr(eventID), DedupeKey: key, Model: row.model, Input: input, Output: output, CacheRead: cacheRead, CacheWrite: cacheWrite, Reasoning: reasoning, CostTicks: grokUint(at(row.value, "costUsdTicks")), TimestampMS: stampPtr, DurationMS: durationPtr})
	}
	return out
}
func nonEmptyString(v any) *string {
	if s, ok := v.(string); ok && s != "" {
		return &s
	}
	return nil
}
func resolveGrokTimestamp(envelope any, meta any) int64 {
	if ms := grokI64(at(meta, "agentTimestampMs")); ms != nil && *ms > 0 {
		return *ms
	}
	if seconds := grokI64(envelope); seconds != nil && *seconds > 0 {
		if *seconds > math.MaxInt64/1000 {
			return math.MaxInt64
		}
		return *seconds * 1000
	}
	return 0
}
func grokI64(v any) *int64 {
	number, ok := v.(json.Number)
	if !ok {
		return nil
	}
	if n, err := strconv.ParseInt(string(number), 10, 64); err == nil {
		return &n
	}
	f, err := strconv.ParseFloat(string(number), 64)
	if err != nil {
		return nil
	}
	var n int64
	if f >= float64(math.MaxInt64) {
		n = math.MaxInt64
	} else if f <= float64(math.MinInt64) {
		n = math.MinInt64
	} else if !math.IsNaN(f) {
		n = int64(f)
	}
	return &n
}
func rustFloatText(s string) (float64, bool) {
	if s == "" || strings.ContainsAny(s, "_xXpP \t\r\n") {
		return 0, false
	}
	f, err := strconv.ParseFloat(s, 64)
	return f, err == nil
}
func grokUint(v any) uint64 {
	var f float64
	switch number := v.(type) {
	case json.Number:
		if n, err := strconv.ParseUint(string(number), 10, 64); err == nil {
			return n
		}
		var err error
		f, err = strconv.ParseFloat(string(number), 64)
		if err != nil {
			return 0
		}
	case string:
		if n, err := rustUint(number); err == nil {
			return n
		}
		var ok bool
		f, ok = rustFloatText(number)
		if !ok {
			return 0
		}
	default:
		return 0
	}
	if math.IsNaN(f) || math.IsInf(f, 0) || f <= 0 {
		return 0
	}
	if f >= float64(^uint64(0)) {
		return ^uint64(0)
	}
	return uint64(f)
}
func GrokFallbackForUpdates(updates string, summaryJSON *string) GrokFallback {
	session, project := "unknown", "unknown"
	dir := filepath.Dir(updates)
	if name := filepath.Base(dir); name != "" && name != "." && name != "/" && utf8.ValidString(name) {
		session = name
	}
	if name := filepath.Base(filepath.Dir(dir)); name != "" && name != "." && name != "/" && utf8.ValidString(name) {
		project = percentDecode(name)
		if project == "" {
			project = "unknown"
		}
	}
	fallback := GrokFallback{SessionID: session, ProjectPath: project}
	if summaryJSON == nil {
		return fallback
	}
	summary, err := decodeSourceValue([]byte(*summaryJSON))
	if err != nil {
		return fallback
	}
	if id := nonEmptyString(at(at(summary, "info"), "id")); id != nil {
		fallback.SessionID = *id
	}
	cwd := nonEmptyString(at(at(summary, "info"), "cwd"))
	if cwd == nil {
		cwd = nonEmptyString(at(summary, "git_root_dir"))
	}
	if cwd != nil {
		fallback.ProjectPath = *cwd
	}
	fallback.DefaultModel = nonEmptyString(at(summary, "current_model_id"))
	return fallback
}
func percentDecode(value string) string {
	raw := []byte(value)
	out := make([]byte, 0, len(raw))
	for i := 0; i < len(raw); {
		if raw[i] == '%' && i+2 < len(raw) {
			hi, lo := hexNibble(raw[i+1]), hexNibble(raw[i+2])
			if hi >= 0 && lo >= 0 {
				out = append(out, byte(hi*16+lo))
				i += 3
				continue
			}
		}
		out = append(out, raw[i])
		i++
	}
	return lossyUTF8(out)
}
func hexNibble(b byte) int {
	switch {
	case b >= '0' && b <= '9':
		return int(b - '0')
	case b >= 'a' && b <= 'f':
		return int(b - 'a' + 10)
	case b >= 'A' && b <= 'F':
		return int(b - 'A' + 10)
	}
	return -1
}
func readUTF8(path string) (string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	if !utf8.Valid(raw) {
		return "", errors.New("stream did not contain valid UTF-8")
	}
	return string(raw), nil
}
func ReadGrokUpdatesHistory(path string, fallback GrokFallback) ([]GrokDelta, error) {
	body, err := readUTF8(path)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	out := []GrokDelta{}
	eachLine(body, func(line string) {
		if !strings.Contains(line, `"turn_completed"`) {
			return
		}
		for _, delta := range ParseGrokTurnCompletedLine(line, fallback) {
			if !seen[delta.DedupeKey] {
				seen[delta.DedupeKey] = true
				out = append(out, delta)
			}
		}
	})
	return out, nil
}
func ReadGrokSessionHistory(sessionDir string) ([]GrokDelta, error) {
	updates := filepath.Join(sessionDir, "updates.jsonl")
	stat, err := os.Stat(updates)
	if os.IsNotExist(err) {
		return []GrokDelta{}, nil
	}
	if err != nil {
		return nil, err
	}
	if !stat.Mode().IsRegular() {
		return []GrokDelta{}, nil
	}
	var summary *string
	if text, err := readUTF8(filepath.Join(sessionDir, "summary.json")); err == nil {
		summary = &text
	}
	return ReadGrokUpdatesHistory(updates, GrokFallbackForUpdates(updates, summary))
}
func DiscoverGrokUpdateFiles(home string) ([]string, error) {
	sessions := filepath.Join(home, "sessions")
	stat, err := os.Stat(sessions)
	if os.IsNotExist(err) {
		return []string{}, nil
	}
	if err != nil {
		return nil, err
	}
	if !stat.IsDir() {
		return []string{}, nil
	}
	out := []string{}
	var walk func(string) error
	walk = func(dir string) error {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			path := filepath.Join(dir, entry.Name())
			if entry.IsDir() {
				if err := walk(path); err != nil {
					return err
				}
			} else if entry.Name() == "updates.jsonl" {
				out = append(out, path)
			}
		}
		return nil
	}
	if err := walk(sessions); err != nil {
		return nil, err
	}
	sort.Strings(out)
	return out, nil
}
func ReadGrokHome(home string) ([]GrokDelta, error) {
	files, err := DiscoverGrokUpdateFiles(home)
	if err != nil {
		return nil, err
	}
	out := []GrokDelta{}
	for _, path := range files {
		rows, err := ReadGrokSessionHistory(filepath.Dir(path))
		if err != nil {
			return nil, err
		}
		out = append(out, rows...)
	}
	return out, nil
}
