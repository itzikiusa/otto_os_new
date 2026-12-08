package usage

import (
	"context"
	"encoding/json"
	"otto/internal/usage/ccusage"
	"strings"
	"time"
)

type CcusageCheck = ccusage.CcusageCheck
type CcusageCheckReq = ccusage.CcusageCheckReq
type CCUsageOptions struct {
	FindNPX func() string
	Run     func(context.Context, string, []string) (json.RawMessage, error)
}

// CcusageCheck is an explicit caller action, not a background launch. Production
// uses the real bounded ccusage process runner; tests inject private executors.
func (e *Engine) CcusageCheck(ctx context.Context, days uint32) CcusageCheck {
	actionCtx, finish, actionErr := e.beginAction(ctx)
	if actionErr == nil {
		ctx = actionCtx
		defer finish()
	}
	days = max(uint32(1), min(days, uint32(90)))
	today := e.now()
	until := today.Format("2006-01-02")
	since := today.AddDate(0, 0, -int(days-1)).Format("2006-01-02")
	args := ccusage.Args(since, until)
	out := CcusageCheck{Command: "npx " + strings.Join(args, " "), Since: since, Until: until, Rows: []ccusage.CcusageDiffRow{}, Daily: []ccusage.CcusageDayRow{}}
	if actionErr != nil {
		message := "could not run npx: " + actionErr.Error()
		out.Error = &message
		return out
	}
	ours, err := e.DailyModelRange(ctx, since, until)
	if err != nil {
		message := "could not read Otto's usage: " + err.Error()
		out.Error = &message
		return out
	}
	find, run := ccusage.FindNPX, ccusage.Run
	if opts := e.options.CCUsage; opts != nil {
		if opts.FindNPX != nil {
			find = opts.FindNPX
		}
		if opts.Run != nil {
			run = opts.Run
		}
	}
	npx := find()
	if npx == "" {
		message := "npx was not found (install Node.js to run ccusage)"
		out.Error = &message
		return out
	}
	started := time.Now()
	raw, err := run(ctx, npx, args)
	out.DurationMS = uint64(time.Since(started).Milliseconds())
	if err != nil {
		message := err.Error()
		out.Error = &message
		return out
	}
	theirs, err := ccusage.ParseDaily(raw)
	if err != nil {
		message := err.Error()
		out.Error = &message
		return out
	}
	diff := ccusage.Compare(ours, theirs)
	out.Ran = true
	out.Rows = diff.Rows
	out.Daily = diff.Daily
	out.TotalsOurs = diff.TotalsOurs
	out.TotalsTheirs = diff.TotalsTheirs
	return out
}
