package dbviewer

import (
	"context"
	"fmt"
	"otto/internal/auth"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/dbdrivers/model"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"weak"
)

const multiRunJobTTL = 30 * time.Minute
const multiRunJobMaxBytes = 32 * 1024 * 1024

type multiRunJobItem struct {
	view               MultiRunItemView
	connection         string
	node               *string
	statement, queryID string
	result             *model.QueryResult
	seq                uint64
}
type multiRunJob struct {
	mu                              sync.Mutex
	id, user                        string
	engine                          model.Engine
	created                         chronotime.Time
	finished                        *chronotime.Time
	status                          string
	concurrency                     int
	stopOnError, readOnly, stopping bool
	preview                         string
	targets                         []PlannedTarget
	items                           []multiRunJobItem
	bytes                           uint64
	seq                             uint64
	cancel                          chan struct{}
	cancelled                       bool
}
type multiRunStore struct {
	mu   sync.Mutex
	jobs map[string]*multiRunJob
}

func newMultiRunStore() *multiRunStore { return &multiRunStore{jobs: map[string]*multiRunJob{}} }
func cloneMultiRunTargets(targets []PlannedTarget) []PlannedTarget {
	out := make([]PlannedTarget, len(targets))
	copy(out, targets)
	for i := range out {
		out[i].Node = clonePointer(out[i].Node)
		if c := out[i].Cluster; c != nil {
			v := *c
			v.Detected = clonePointer(c.Detected)
			v.DatabaseEngine = clonePointer(c.DatabaseEngine)
			v.Applied = clonePointer(c.Applied)
			v.Note = clonePointer(c.Note)
			v.Candidates = append([]string{}, c.Candidates...)
			out[i].Cluster = &v
		}
	}
	return out
}
func cloneMultiRunItemView(v MultiRunItemView) MultiRunItemView {
	v.Values = append([]ParamValue{}, v.Values...)
	v.OnCluster = append([]string{}, v.OnCluster...)
	v.DurationMS = clonePointer(v.DurationMS)
	v.RowCount = clonePointer(v.RowCount)
	v.RowsAffected = clonePointer(v.RowsAffected)
	v.Message = clonePointer(v.Message)
	v.Error = clonePointer(v.Error)
	return v
}
func (j *multiRunJob) summary() MultiRunSummary {
	statuses := make([]string, len(j.items))
	for i := range j.items {
		statuses[i] = j.items[i].view.Status
	}
	return SummarizeMultiRun(statuses)
}
func (j *multiRunJob) bump(i int) {
	j.seq++
	if i >= 0 && i < len(j.items) {
		j.items[i].seq = j.seq
	}
}
func (j *multiRunJob) view(since *uint64) MultiRunJobView {
	partial := since != nil && *since <= j.seq
	out := MultiRunJobView{ID: j.id, Status: j.status, Engine: j.engine, CreatedAt: j.created.RFC3339(), Concurrency: j.concurrency, StopOnError: j.stopOnError, ReadOnly: j.readOnly, StatementPreview: j.preview, Summary: j.summary(), Targets: []PlannedTarget{}, Items: []MultiRunItemView{}, Seq: j.seq, Partial: partial}
	if j.finished != nil {
		f := j.finished.RFC3339()
		out.FinishedAt = &f
	}
	if !partial {
		out.Targets = cloneMultiRunTargets(j.targets)
	}
	for _, item := range j.items {
		if !partial || item.seq > *since {
			out.Items = append(out.Items, cloneMultiRunItemView(item.view))
		}
	}
	return out
}
func (s *Service) MultiRunStart(ctx context.Context, user string, req StartMultiRunRequest) (MultiRunJobView, MultiRunPlan, error) {
	owned, release, e := s.AdmitOperation(ctx)
	if e != nil {
		return MultiRunJobView{}, MultiRunPlan{}, e
	}
	defer release()
	ctx = owned
	plan, e := s.MultiRunPlan(ctx, user, req.MultiRunSpec)
	if e != nil {
		return MultiRunJobView{}, plan, e
	}
	fail := func(kind core.Kind, detail string) (MultiRunJobView, MultiRunPlan, error) {
		return MultiRunJobView{}, MultiRunPlan{}, core.Error{Kind: kind, Detail: detail}
	}
	if req.PlanHash != nil && *req.PlanHash != "" && *req.PlanHash != plan.PlanHash {
		return fail(core.Conflict, "plan_changed: the final statements changed since the preview — review them again before running")
	}
	if req.ReadOnly && plan.WriteCount > 0 {
		return fail(core.Forbidden, fmt.Sprintf("%sthis multi-run was requested read-only; %d run(s) are classified as writes/DDL", ReadOnlyPrefix, plan.WriteCount))
	}
	if plan.NeedsConfirm && req.ConfirmWrite && auth.RequestIsAgent(ctx) {
		return fail(core.Forbidden, agentConfirmRefused)
	}
	if plan.NeedsConfirm && !req.ConfirmWrite {
		names := []string{}
		count := 0
		for _, run := range plan.Runs {
			if run.NeedsConfirm {
				count++
				name := plan.Targets[run.Target].Label
				if len(names) == 0 || names[len(names)-1] != name {
					names = append(names, name)
				}
			}
		}
		return fail(core.Conflict, fmt.Sprintf("%s%d run(s) write to production / read-only targets (%s); confirm the writes to run them", WriteBlockedPrefix, count, strings.Join(names, ", ")))
	}
	concurrency := 1
	if req.Concurrency != nil {
		concurrency = int(max(uint64(1), min(uint64(8), *req.Concurrency)))
	}
	rows := uint64(MultiRunDefaultRows)
	if req.MaxRows != nil {
		rows = max(uint64(1), min(uint64(MultiRunMaxRows), *req.MaxRows))
	}
	id := core.NewID()
	j := &multiRunJob{id: id, user: user, engine: plan.Engine, created: chronotime.Now(), status: "running", concurrency: concurrency, stopOnError: req.StopOnError, readOnly: req.ReadOnly, preview: multiRunClip(req.Statement, 160), targets: cloneMultiRunTargets(plan.Targets), items: make([]multiRunJobItem, len(plan.Runs)), cancel: make(chan struct{})}
	for i, run := range plan.Runs {
		target := plan.Targets[run.Target]
		j.items[i] = multiRunJobItem{view: MultiRunItemView{Index: run.Index, Target: run.Target, Label: run.Label, Values: append([]ParamValue{}, run.Values...), StatementPreview: multiRunClip(run.Statement, 160), OnCluster: append([]string{}, run.OnCluster...), IsWrite: run.IsWrite, Status: "pending"}, connection: target.ConnectionID, node: clonePointer(target.Node), statement: run.Statement, queryID: fmt.Sprintf("multirun-%s-%d", id, run.Index)}
	}
	s.multiRuns.mu.Lock()
	if len(s.multiRuns.jobs) >= 10 {
		var oldest *multiRunJob
		for _, candidate := range s.multiRuns.jobs {
			candidate.mu.Lock()
			finished := candidate.status != "running"
			candidate.mu.Unlock()
			if finished && (oldest == nil || candidate.created.Before(oldest.created)) {
				oldest = candidate
			}
		}
		if oldest == nil {
			s.multiRuns.mu.Unlock()
			return fail(core.Conflict, "10 multi-runs are already running — wait for one to finish")
		}
		delete(s.multiRuns.jobs, oldest.id)
	}
	s.multiRuns.jobs[id] = j
	s.multiRuns.mu.Unlock()
	view := j.view(nil)
	run := auth.CarryRequestCredential(ctx, context.WithoutCancel(ctx))
	request := model.QueryRequest{MaxRows: &rows, TimeoutMS: clonePointer(req.TimeoutMS), Mask: clonePointer(req.Mask), ReadOnly: req.ReadOnly, ConfirmWrite: req.ConfirmWrite}
	jobContext, jobLease, e := s.operations.admit(run)
	if e != nil {
		s.multiRuns.mu.Lock()
		delete(s.multiRuns.jobs, id)
		s.multiRuns.mu.Unlock()
		return MultiRunJobView{}, MultiRunPlan{}, e
	}
	go func() { defer jobLease.release(); s.runMultiRunJob(jobContext, j, request) }()
	return view, plan, nil
}
func (s *Service) runMultiRunJob(ctx context.Context, j *multiRunJob, base model.QueryRequest) {
	var next atomic.Int64
	var group sync.WaitGroup
	for range min(j.concurrency, max(1, len(j.items))) {
		group.Add(1)
		go func() {
			defer group.Done()
			for {
				index := int(next.Add(1) - 1)
				if index >= len(j.items) {
					return
				}
				s.runMultiRunItem(ctx, j, index, base)
			}
		}()
	}
	group.Wait()
	j.mu.Lock()
	for i := range j.items {
		if j.items[i].view.Status == "pending" {
			status := "cancelled"
			if j.stopping && !j.cancelled {
				status = "skipped"
			}
			j.items[i].view.Status = status
			j.bump(i)
		}
	}
	j.bump(-1)
	j.status = "done"
	if j.cancelled {
		j.status = "cancelled"
	}
	now := chronotime.Now()
	j.finished = &now
	j.mu.Unlock()
	store := weak.Make(s.multiRuns)
	id := j.id
	time.AfterFunc(multiRunJobTTL, func() {
		if current := store.Value(); current != nil {
			current.mu.Lock()
			delete(current.jobs, id)
			current.mu.Unlock()
		}
	})
}
func (s *Service) runMultiRunItem(ctx context.Context, j *multiRunJob, index int, base model.QueryRequest) {
	j.mu.Lock()
	item := &j.items[index]
	if item.view.Status != "pending" {
		j.mu.Unlock()
		return
	}
	j.bump(index)
	if j.cancelled {
		item.view.Status = "cancelled"
		j.mu.Unlock()
		return
	}
	if j.stopping {
		item.view.Status = "skipped"
		j.mu.Unlock()
		return
	}
	item.view.Status = "running"
	request := cloneRequest(base)
	request.Statement = item.statement
	request.Node = clonePointer(item.node)
	request.QueryID = clonePointer(&item.queryID)
	connection, queryID := item.connection, item.queryID
	j.mu.Unlock()
	started := time.Now()
	run, stop := context.WithCancel(ctx)
	defer stop()
	done := make(chan executionOutcome, 1)
	go func() { result, e := s.Run(run, connection, j.user, request); done <- executionOutcome{result, e} }()
	var outcome executionOutcome
	select {
	case outcome = <-done:
	case <-j.cancel:
		stop()
		_, _ = s.Cancel(ctx, connection, j.user, queryID)
		outcome.err = core.Error{Kind: core.Conflict, Detail: "cancelled"}
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	j.bump(index)
	item = &j.items[index]
	elapsed := uint64(time.Since(started).Milliseconds())
	item.view.DurationMS = &elapsed
	failed := false
	if outcome.err != nil {
		item.view.Status = "failed"
		failed = true
		if j.cancelled {
			item.view.Status = "cancelled"
			failed = false
		}
		message := outcome.err.Error()
		item.view.Error = &message
	} else {
		result := outcome.result
		sets := append([]model.QueryResult{result}, result.MoreResults...)
		var rows uint64
		var affected *uint64
		for _, set := range sets {
			rows += set.Stats.RowCount
			if set.RowsAffected != nil {
				if affected == nil {
					affected = new(uint64)
				}
				*affected += *set.RowsAffected
			}
		}
		item.view.RowCount = &rows
		item.view.RowsAffected = affected
		item.view.Status = "ok"
		item.view.Message = clonePointer(result.Message)
		for _, set := range sets {
			if set.Errored {
				failed = true
				item.view.Status = "failed"
				item.view.Message = nil
				message := "a statement in the batch failed"
				if set.Message != nil {
					message = *set.Message
				}
				item.view.Error = &message
				break
			}
		}
		size := resultBytes(result)
		if j.bytes+size <= multiRunJobMaxBytes {
			j.bytes += size
			item.result = &result
			item.view.HasResult = true
		} else {
			item.view.ResultDropped = true
		}
	}
	if failed && j.stopOnError {
		j.stopping = true
	}
}
func (s *Service) multiRunJob(user string, root bool, id string) (*multiRunJob, error) {
	s.multiRuns.mu.Lock()
	j := s.multiRuns.jobs[id]
	s.multiRuns.mu.Unlock()
	if j == nil || !root && j.user != user {
		return nil, core.Error{Kind: core.NotFound, Detail: "multi-run"}
	}
	return j, nil
}
func (s *Service) MultiRunGetSince(user string, root bool, id string, since *uint64) (MultiRunJobView, error) {
	j, e := s.multiRunJob(user, root, id)
	if e != nil {
		return MultiRunJobView{}, e
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.view(since), nil
}
func (s *Service) MultiRunList(user string, root bool) []MultiRunJobBrief {
	s.multiRuns.mu.Lock()
	jobs := []*multiRunJob{}
	for _, j := range s.multiRuns.jobs {
		jobs = append(jobs, j)
	}
	s.multiRuns.mu.Unlock()
	sort.Slice(jobs, func(i, k int) bool { return jobs[i].created.After(jobs[k].created) })
	out := []MultiRunJobBrief{}
	for _, j := range jobs {
		if !root && j.user != user {
			continue
		}
		j.mu.Lock()
		view := j.view(nil)
		out = append(out, MultiRunJobBrief{ID: view.ID, Status: view.Status, Engine: view.Engine, CreatedAt: view.CreatedAt, FinishedAt: view.FinishedAt, StatementPreview: view.StatementPreview, TargetCount: len(j.targets), Summary: view.Summary})
		j.mu.Unlock()
	}
	return out
}
func (s *Service) MultiRunItem(user string, root bool, id string, index int) (MultiRunItemDetail, error) {
	j, e := s.multiRunJob(user, root, id)
	if e != nil {
		return MultiRunItemDetail{}, e
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if index < 0 || index >= len(j.items) {
		return MultiRunItemDetail{}, core.Error{Kind: core.NotFound, Detail: "multi-run item"}
	}
	item := j.items[index]
	out := MultiRunItemDetail{Item: cloneMultiRunItemView(item.view), ConnectionID: item.connection, Node: clonePointer(item.node), Statement: item.statement}
	if item.result != nil {
		result := cloneResult(*item.result)
		out.Result = &result
	}
	return out, nil
}
func (s *Service) MultiRunCancel(user string, root bool, id string) (MultiRunJobView, error) {
	j, e := s.multiRunJob(user, root, id)
	if e != nil {
		return MultiRunJobView{}, e
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.status == "running" {
		if !j.cancelled {
			j.cancelled = true
			close(j.cancel)
		}
		for i := range j.items {
			if j.items[i].view.Status == "pending" {
				j.items[i].view.Status = "cancelled"
				j.bump(i)
			}
		}
	}
	return j.view(nil), nil
}
