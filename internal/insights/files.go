package insights

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"otto/internal/chronotime"
	"otto/internal/insightsroute"
	"otto/internal/orderedjson"
	"otto/internal/serdejson"
	"otto/internal/transcript"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

type Config struct {
	Daily    bool   `json:"daily"`
	Weekly   bool   `json:"weekly"`
	Monthly  bool   `json:"monthly"`
	Provider string `json:"provider"`
	Model    string `json:"model"`
}

func (c Config) Enabled(k Kind) bool {
	switch k {
	case Day:
		return c.Daily
	case Week:
		return c.Weekly
	case Month:
		return c.Monthly
	}
	return false
}

var configSchema = insightsroute.ConfigSchema

func ReadConfig(dir string) Config {
	raw, e := os.ReadFile(transcript.JoinPath(dir, "config.json"))
	if e != nil || !utf8.Valid(raw) {
		return Config{}
	}
	fields, invalid := serdejson.Parse(raw, configSchema)
	if invalid != nil {
		slog.Warn("insights: config unreadable, using defaults", "error", invalid)
		return Config{}
	}
	b, _ := json.Marshal(fields)
	var c Config
	if json.Unmarshal(b, &c) != nil {
		return Config{}
	}
	return c
}

var tempSequence atomic.Uint64

func uniqueTemp(path string) string {
	return fmt.Sprintf("%s.%d-%d.tmp", path, os.Getpid(), tempSequence.Add(1)-1)
}
func writeAtomic(path string, body []byte) error {
	temp := uniqueTemp(path)
	if e := os.WriteFile(temp, body, 0666); e != nil {
		_ = os.Remove(temp)
		return e
	}
	if e := os.Rename(temp, path); e != nil {
		_ = os.Remove(temp)
		return e
	}
	return nil
}
func pretty(v any) ([]byte, error) {
	raw, e := orderedjson.Marshal(v)
	if e != nil {
		return nil, e
	}
	var b bytes.Buffer
	e = json.Indent(&b, raw, "", "  ")
	return b.Bytes(), e
}
func WriteConfig(dir string, c Config) error {
	if e := os.MkdirAll(dir, 0777); e != nil {
		return e
	}
	b, e := pretty(c)
	if e != nil {
		b = []byte("{}")
	}
	return writeAtomic(transcript.JoinPath(dir, "config.json"), b)
}

type ScheduleAttempt struct {
	Period     string          `json:"period"`
	Attempts   uint32          `json:"attempts"`
	LastError  *string         `json:"last_error"`
	GaveUp     bool            `json:"gave_up"`
	NoActivity bool            `json:"no_activity"`
	At         chronotime.Time `json:"at"`
}
type ConfigView struct {
	Config
	ScheduleStatus map[string]ScheduleAttempt `json:"schedule_status"`
}

var scheduleSchema = serdejson.Schema{Name: "ScheduleAttempt", Fields: []serdejson.Field{{Name: "period", Kind: serdejson.String, Required: true}, {Name: "attempts", Kind: serdejson.Uint32, Required: true}, {Name: "last_error", Kind: serdejson.String, Nullable: true}, {Name: "gave_up", Kind: serdejson.Bool, Required: true}, {Name: "no_activity", Kind: serdejson.Bool, Default: true}, {Name: "at", Kind: serdejson.String, Required: true}}}

func ReadScheduleStatus(dir string) map[string]ScheduleAttempt {
	empty := map[string]ScheduleAttempt{}
	raw, e := os.ReadFile(transcript.JoinPath(dir, "schedule-state.json"))
	if e != nil || !utf8.Valid(raw) {
		return empty
	}
	rows, invalid := serdejson.ParseMap(raw, serdejson.Field{Kind: serdejson.Struct, Schema: &scheduleSchema})
	if invalid != nil {
		return empty
	}
	out := map[string]ScheduleAttempt{}
	for k, raw := range rows {
		var r ScheduleAttempt
		if json.Unmarshal(raw, &r) != nil {
			return empty
		}
		out[k] = r
	}
	return out
}

var scheduleLock sync.Mutex

func writeScheduleStatus(dir, word string, a *ScheduleAttempt) {
	scheduleLock.Lock()
	defer scheduleLock.Unlock()
	all := ReadScheduleStatus(dir)
	if a == nil {
		if _, ok := all[word]; !ok {
			return
		}
		delete(all, word)
	} else {
		if old, ok := all[word]; ok && sameAttempt(old, *a) {
			return
		}
		all[word] = *a
	}
	raw, e := pretty(all)
	if e == nil {
		e = os.MkdirAll(dir, 0777)
	}
	if e == nil {
		e = writeAtomic(transcript.JoinPath(dir, "schedule-state.json"), raw)
	}
	if e != nil {
		slog.Warn("insights: couldn't record the scheduled-run status", "error", e)
	}
}
func sameAttempt(a, b ScheduleAttempt) bool {
	return a.Period == b.Period && a.Attempts == b.Attempts && a.GaveUp == b.GaveUp && a.NoActivity == b.NoActivity && a.At == b.At && (a.LastError == nil && b.LastError == nil || a.LastError != nil && b.LastError != nil && *a.LastError == *b.LastError)
}
func completionManifest(path string) any {
	raw, e := os.ReadFile(path)
	if e != nil || !utf8.Valid(raw) {
		return nil
	}
	v, e := orderedjson.Decode(raw)
	if e != nil {
		return nil
	}
	return v
}
func valueAt(v any, key string) any {
	if o, ok := v.(*orderedjson.Object); ok {
		x, _ := o.Get(key)
		return x
	}
	return nil
}
func indexHasPeriod(dir, key string) bool {
	v := completionManifest(transcript.JoinPath(dir, "index.json"))
	rows, _ := valueAt(v, "series").([]any)
	for _, r := range rows {
		if valueAt(r, "period_key") == key {
			return true
		}
	}
	return false
}
func PeriodDone(dir string, k Kind, a, b time.Time) bool {
	key := PeriodKey(k, a, b)
	base, stem, ok := artifactStem(dir, key)
	if !ok || !indexHasPeriod(dir, key) || !isFile(transcript.JoinPath(base, "report-"+stem+".html")) {
		return false
	}
	manifest := transcript.JoinPath(base, "completion-"+stem+".json")
	if _, e := os.Stat(manifest); e != nil {
		return true
	}
	return valueAt(completionManifest(manifest), "complete") == true && isFile(transcript.JoinPath(base, "summary-"+stem+".md")) && isFile(transcript.JoinPath(base, "metrics-"+stem+".json"))
}
func isFile(path string) bool { info, e := os.Stat(path); return e == nil && info.Mode().IsRegular() }
func nextAttempt(previous any, manual bool) uint64 {
	if manual {
		return 0
	}
	if valueAt(previous, "complete") != true {
		if n, ok := valueAt(previous, "attempt").(json.Number); ok {
			var u uint64
			if json.Unmarshal([]byte(n), &u) == nil {
				return u + 1
			}
		}
	}
	return 1
}
func catchUpAllowed(dir, key string) bool {
	base, stem, ok := artifactStem(dir, key)
	if !ok {
		return true
	}
	m := completionManifest(transcript.JoinPath(base, "completion-"+stem+".json"))
	if valueAt(m, "complete") == true {
		return valueAt(m, "no_activity") != true
	}
	if m != nil {
		var n uint64
		if b, ok := valueAt(m, "attempt").(json.Number); ok {
			_ = json.Unmarshal([]byte(b), &n)
		}
		return valueAt(m, "stopped") != true && n < 3
	}
	return true
}
func markStopped(path, id string) error {
	m := completionManifest(path)
	if valueAt(m, "run_id") != id || valueAt(m, "complete") == true {
		return nil
	}
	o, ok := m.(*orderedjson.Object)
	if !ok {
		return nil
	}
	o.Set("stopped", true)
	b, e := orderedjson.Marshal(o)
	if e != nil {
		return e
	}
	return writeAtomic(path, b)
}

func recoveryMode(dir, key string, mode RunMode) RunMode {
	if mode != Scheduled {
		return mode
	}
	base, stem, ok := artifactStem(dir, key)
	if !ok {
		return mode
	}
	if indexHasPeriod(dir, key) {
		return Recovery
	}
	for _, name := range []string{"completion-" + stem + ".json", "metrics-" + stem + ".json", "report-" + stem + ".html"} {
		if _, e := os.Stat(transcript.JoinPath(base, name)); e == nil {
			return Recovery
		}
	}
	return mode
}
