package insights

import (
	"crypto/sha256"
	"fmt"
	"os"
	"otto/internal/orderedjson"
	"otto/internal/skills"
	"otto/internal/transcript"
	"time"
)

type RunMode uint8

const (
	Manual RunMode = iota
	Scheduled
	Recovery
)

func BuildRunPrompt(k Kind, offset int64, asOf time.Time, collector string, mode RunMode) string {
	path, _ := orderedjson.Marshal(collector)
	force := ""
	if mode != Scheduled {
		force = " --force"
	}
	existing := "If the period was already generated, note that and stop."
	if mode == Manual {
		existing = "The user explicitly requested generation: replace this period's report even if it already exists. Retain --force for every collection step."
	} else if mode == Recovery {
		existing = "The previous attempt was interrupted. Retain --force for every collection step and finish ALL artifacts and index.action_ledger even if HTML already exists."
	}
	return fmt.Sprintf("Run the `insights` skill to generate the usage report for the %s period at --offset %d (the previous %s when offset is 1). Use the pinned collector at %s for every collection step (including facet extraction and re-collection) with `--period %s --offset %d --as-of %s%s`. Keep this calendar reference even if the date changes. Follow the skill's full method (collect, classify facet-less sessions, compare to the prior comparable period, render the self-contained HTML report), and store all three artifacts (report HTML, summary markdown, metrics JSON) plus update index.json. The report is for the period that ended; do not ask the user any questions — run it end-to-end and stop when the all artifacts are written. %s", k.Period(), offset, k.Period(), path, k.Period(), offset, asOf.Format("2006-01-02"), force, existing)
}
func materializeCollector(dir string) (string, error) {
	source, ok := skills.BundledFile("insights", "scripts/collect_insights.py")
	if !ok {
		return "", fmt.Errorf("bundled insights collector missing: %w", os.ErrNotExist)
	}
	collectors := transcript.JoinPath(dir, "collectors")
	if e := os.MkdirAll(collectors, 0777); e != nil {
		return "", e
	}
	path := transcript.JoinPath(collectors, fmt.Sprintf("%x.py", sha256.Sum256([]byte(source))))
	pending, e := os.CreateTemp(collectors, ".collector-*")
	if e != nil {
		return "", e
	}
	defer os.Remove(pending.Name())
	if _, e = pending.WriteString(source); e != nil {
		pending.Close()
		return "", e
	}
	if e = pending.Close(); e != nil {
		return "", e
	}
	if e = os.Link(pending.Name(), path); e != nil {
		if !os.IsExist(e) {
			return "", e
		}
		current, e := os.ReadFile(path)
		if e != nil {
			return "", e
		}
		if string(current) != source {
			return "", fmt.Errorf("pinned insights collector changed")
		}
	}
	return path, nil
}
