package insights

import (
	"otto/internal/chronotime"
	"otto/internal/sessionmodel"
	"otto/internal/transcript"
	"sort"
	"strings"
	"time"
)

type ActiveRun struct {
	RunID          string          `json:"run_id"`
	ReportKey      string          `json:"report_key"`
	ReportRevision *string         `json:"report_revision"`
	StartedAt      chronotime.Time `json:"started_at"`
}

func runCompleted(dir string, r ActiveRun) bool {
	base, stem, ok := artifactStem(dir, r.ReportKey)
	if !ok {
		return false
	}
	m := completionManifest(transcript.JoinPath(base, "completion-"+stem+".json"))
	if valueAt(m, "complete") != true || valueAt(m, "run_id") != r.RunID || !indexHasPeriod(dir, r.ReportKey) {
		return false
	}
	for _, name := range []string{"report-" + stem + ".html", "summary-" + stem + ".md", "metrics-" + stem + ".json"} {
		if !isFile(transcript.JoinPath(base, name)) {
			return false
		}
	}
	return true
}

// ActiveRuns is source mutable registry state; its owner serializes compound
// admission/check/spawn operations under the process-wide registry mutex.
type ActiveRuns struct{ runs map[string]ActiveRun }

func cloneRun(r ActiveRun) ActiveRun {
	if r.ReportRevision != nil {
		r.ReportRevision = strptr(*r.ReportRevision)
	}
	return r
}
func slot(dir, key string) string { return dir + "|" + key }
func (r *ActiveRuns) Register(dir string, a ActiveRun) {
	if r.runs == nil {
		r.runs = map[string]ActiveRun{}
	}
	r.runs[slot(dir, a.ReportKey)] = cloneRun(a)
}
func (r *ActiveRuns) Live(dir, key string, alive func(ActiveRun) bool) *ActiveRun {
	s := slot(dir, key)
	a, ok := r.runs[s]
	if !ok {
		return nil
	}
	if !alive(cloneRun(a)) {
		delete(r.runs, s)
		return nil
	}
	a = cloneRun(a)
	return &a
}
func (r *ActiveRuns) AllLive(dir string, alive func(ActiveRun) bool) []ActiveRun {
	prefix := dir + "|"
	out := []ActiveRun{}
	for key, a := range r.runs {
		if !strings.HasPrefix(key, prefix) {
			continue
		}
		if !alive(cloneRun(a)) {
			delete(r.runs, key)
			continue
		}
		out = append(out, cloneRun(a))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].StartedAt.Before(out[j].StartedAt) })
	return out
}
func (r *ActiveRuns) RemoveRun(dir, id string) *ActiveRun {
	prefix := dir + "|"
	for key, a := range r.runs {
		if strings.HasPrefix(key, prefix) && a.RunID == id {
			delete(r.runs, key)
			a = cloneRun(a)
			return &a
		}
	}
	return nil
}

const pendingPrefix = "pending:"
const runHardCap = 2 * time.Hour
const runIdleGrace = 10 * time.Minute
const runPoll = 30 * time.Second

func ageDuration(now, then chronotime.Time) time.Duration {
	delta := now.Sub(then)
	d, e := delta.ToDuration()
	if e == nil {
		return d
	}
	if delta.NumSeconds() < 0 {
		return time.Duration(-1 << 63)
	}
	return time.Duration(1<<63 - 1)
}
func pendingAge(r ActiveRun, now chronotime.Time) (time.Duration, bool) {
	if !strings.HasPrefix(r.RunID, pendingPrefix) {
		return 0, false
	}
	return ageDuration(now, r.StartedAt), true
}
func sessionWorking(status sessionmodel.Status, archived bool, last, started, now chronotime.Time) bool {
	if archived || ageDuration(now, started) > runHardCap {
		return false
	}
	switch status {
	case sessionmodel.Exited, sessionmodel.Reconnectable:
		return false
	case sessionmodel.Idle:
		return ageDuration(now, last) < runIdleGrace
	case sessionmodel.Running, sessionmodel.Working:
		return true
	}
	return false
}

type PeriodAttempts struct{ attempts map[string]uint32 }

func (a *PeriodAttempts) Admit(key string) bool {
	if a.attempts == nil {
		a.attempts = map[string]uint32{}
	}
	if a.attempts[key] >= 3 {
		return false
	}
	a.attempts[key]++
	return true
}
func (a *PeriodAttempts) Count(key string) uint32 { return a.attempts[key] }
func (a *PeriodAttempts) RetainDue(due []string) {
	keep := map[string]bool{}
	for _, s := range due {
		keep[s] = true
	}
	for s := range a.attempts {
		if !keep[s] {
			delete(a.attempts, s)
		}
	}
}
