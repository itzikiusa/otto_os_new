package designassist

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"otto/internal/agentrun"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/designhall"
	"otto/internal/events"
	"otto/internal/identity"
	"otto/internal/orderedjson"
	"otto/internal/rustutf8"
	"otto/internal/workspaces"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/sys/unix"
)

const TurnCap = 20 * time.Minute
const StuckAfter = 10 * time.Minute

type turnJob struct {
	runtime                *Runtime
	ws                     workspaces.Workspace
	user                   identity.User
	artifact               designhall.DesignArtifact
	turnID                 string
	mode                   Mode
	branch                 string
	direction              *string
	provider               string
	model, existingSession *string
	adapter                Adapter
	dir, agentPath         string
	workFile               *string
	baseDoc                []byte
	baseSource             string
	baseVersion            *string
	prompt, userPrompt     string
	offered                []designhall.OfferedRef
	ruleKeys               []string
	brand, selection       json.RawMessage
	ready                  chan string
}
type turnOutcome struct {
	Status         string
	VersionID      *string
	Citations      designhall.CitationReport
	Findings       []json.RawMessage
	Message, Error *string
}

func emptyOutcome() turnOutcome {
	return turnOutcome{Citations: designhall.CitationReport{Cited: []designhall.CitedRef{}, Unverified: []string{}}, Findings: []json.RawMessage{}}
}
func cloneOutcome(o turnOutcome) turnOutcome {
	o.VersionID = copyPtr(o.VersionID)
	o.Message = copyPtr(o.Message)
	o.Error = copyPtr(o.Error)
	o.Citations.Cited = cloneCited(o.Citations.Cited)
	o.Citations.Unverified = append([]string{}, o.Citations.Unverified...)
	o.Citations.Why = copyPtr(o.Citations.Why)
	findings := make([]json.RawMessage, len(o.Findings))
	for i, b := range o.Findings {
		findings[i] = append(json.RawMessage(nil), b...)
	}
	o.Findings = findings
	return o
}

type proposalKind uint8

const (
	proposalReview proposalKind = iota + 1
	proposalUnchanged
	proposalCommit
)

type proposal struct {
	kind proposalKind
	out  turnOutcome
	doc  []byte
}
type designTurn struct {
	job                       turnJob
	title, donePath, doneLine string
	readyOnce                 sync.Once
	partialMu                 sync.Mutex
	partial                   *turnOutcome
}

func newDesignTurn(job turnJob) *designTurn {
	path, line := doneMarker(*job.runtime.o.Temps)
	title := "Design: " + job.artifact.Title
	if job.branch != "main" {
		_, k, _ := designhall.ParseVariantBranch(job.branch)
		title = fmt.Sprintf("Design variant %d: %s", k, job.artifact.Title)
	}
	return &designTurn{job: job, title: title, donePath: path, doneLine: line}
}
func (t *designTurn) closeReady(id string) {
	if t.job.ready == nil {
		return
	}
	t.readyOnce.Do(func() {
		if id != "" {
			t.job.ready <- id
		}
		close(t.job.ready)
	})
}
func (t *designTurn) close()                     { _ = unix.Unlink(t.donePath); t.closeReady("") }
func (t *designTurn) BusyKey() string            { return t.job.artifact.ID }
func (t *designTurn) Load(context.Context) error { return nil }
func (t *designTurn) Prompt() string             { return t.job.prompt + t.doneLine }
func (t *designTurn) Turn(prompt string) agentrun.AgentTurn {
	j := t.job
	meta := fields("source", "design_assist", "artifact_id", j.artifact.ID, "turn_id", j.turnID, "mode", string(j.mode), "branch", j.branch)
	if j.model != nil {
		if m := strings.TrimSpace(*j.model); m != "" {
			meta.Set("model", m)
		}
	}
	raw, _ := orderedjson.Marshal(meta)
	return agentrun.AgentTurn{Workspace: j.ws, User: j.user, Request: agentrun.TurnRequest{ExistingSessionID: copyPtr(j.existingSession), Title: t.title, CWD: rustutf8.Lossy([]byte(j.dir)), Provider: j.provider, Meta: raw, Prompt: prompt, StuckAfter: StuckAfter}, DoneFile: ptr(t.donePath)}
}
func (t *designTurn) TurnCap() *time.Duration { return ptr(TurnCap) }
func (t *designTurn) Live() agentrun.AssistLive {
	var path *string
	if t.job.branch == "main" && t.job.mode.Edits() {
		path = ptr(t.job.agentPath)
	}
	return agentrun.AssistLive{Path: path, Cap: designhall.MaxContentBytes, Base: []byte(t.job.baseSource)}
}
func (t *designTurn) OnLive(b []byte) {
	if !utf8.Valid(b) {
		return
	}
	j := t.job
	doc, e := j.adapter.Wrap(j.baseDoc, string(b))
	if e != nil || ValidateDocument(j.adapter.Format, doc) != nil {
		return
	}
	spec := designhall.Spec(j.adapter.Format)
	var content *string
	if spec != nil {
		content = designhall.EventContent(*spec, doc)
	}
	_, _ = j.runtime.o.Events.Publish(events.DesignArtifactUpdated{WorkspaceID: j.artifact.WorkspaceID, ArtifactID: j.artifact.ID, Format: j.adapter.Format, Change: "live", Content: content})
}
func (t *designTurn) Report(state agentrun.AssistState) {
	if state.Kind != agentrun.AssistRunning || state.SessionID == nil {
		return
	}
	j := t.job
	sid := *state.SessionID
	if turn := j.runtime.registry.update(j.artifact.ID, j.turnID, func(v *Turn) { v.SessionID = ptr(sid); v.Status = "running" }); turn != nil {
		j.runtime.emitTurn(*turn)
	}
	t.closeReady(sid)
}
func (t *designTurn) Remember(ctx context.Context, sid string, _ bool) {
	j := t.job
	if j.branch != "main" {
		return
	}
	raw, _ := orderedjson.Marshal(fields("assist", fields("session_id", sid, "provider", j.provider)))
	_, _ = j.runtime.o.Design.UpdateMeta(ctx, j.artifact.ID, designhall.UpdateArtifactInput{Meta: ptr(json.RawMessage(raw))}, designhall.UserAuthor(j.user.ID))
}
func (t *designTurn) partialOutcome() turnOutcome {
	t.partialMu.Lock()
	defer t.partialMu.Unlock()
	if t.partial == nil {
		return emptyOutcome()
	}
	return cloneOutcome(*t.partial)
}
func (t *designTurn) Parse(_ context.Context, reply string) (proposal, error) {
	j := t.job
	findings := []json.RawMessage{}
	if b := readCapped(filepath.Join(j.dir, "findings.json"), 64*1024); b != nil {
		findings = ParseFindings([]byte(rustutf8.Lossy(b)))
	}
	var prov json.RawMessage
	if b := readCapped(filepath.Join(j.dir, "provenance.json"), 16*1024); b != nil {
		if v, e := orderedjson.Decode(b); e == nil && object(v) != nil {
			prov = b
		}
	}
	out := turnOutcome{Status: "unchanged", Citations: designhall.VerifyCitations(j.offered, reply, prov), Findings: findings, Message: SummaryLine(reply)}
	t.partialMu.Lock()
	t.partial = ptr(cloneOutcome(out))
	t.partialMu.Unlock()
	if !j.mode.Edits() {
		return proposal{kind: proposalReview, out: out}, nil
	}
	after := readCapped(j.agentPath, designhall.MaxContentBytes)
	src, found := "", false
	if after != nil && !bytes.Equal(after, []byte(j.baseSource)) && !asciiBlank(after) {
		if !utf8.Valid(after) {
			return proposal{}, invalid("the agent wrote a non-UTF-8 file")
		}
		src, found = string(after), true
	} else {
		src, found = agentrun.ExtractFenced(reply, j.adapter.Fence)
	}
	if !found {
		return proposal{kind: proposalUnchanged, out: out}, nil
	}
	doc, e := j.adapter.Wrap(j.baseDoc, src)
	if e == nil {
		e = ValidateDocument(j.adapter.Format, doc)
	}
	if e != nil {
		return proposal{}, invalid(fmt.Sprintf("the agent produced an invalid %s document — nothing committed: %v", j.adapter.Format, e))
	}
	return proposal{kind: proposalCommit, out: out, doc: doc}, nil
}
func asciiBlank(b []byte) bool {
	for _, c := range b {
		switch c {
		case ' ', '\t', '\n', '\r', '\v', '\f':
		default:
			return false
		}
	}
	return true
}
func (t *designTurn) restore(ctx context.Context) {
	j := t.job
	if j.branch != "main" {
		return
	}
	if e := restoreDocument(context.WithoutCancel(ctx), j.runtime.o.Design, j.artifact, j.adapter, j.workFile, j.agentPath); e != nil {
		slog.Warn("restore design working head", "artifact", j.artifact.ID, "error", e)
	}
}
func (t *designTurn) Apply(ctx context.Context, p proposal, sid string) (turnOutcome, error) {
	if p.kind == proposalReview {
		t.restore(ctx)
		return p.out, nil
	}
	if p.kind == proposalUnchanged {
		return p.out, nil
	}
	if p.kind != proposalCommit {
		return turnOutcome{}, invalid("invalid internal design proposal")
	}
	j := t.job
	out := p.out
	s := j.runtime.o.Design
	author := designhall.Author{Kind: "agent", ID: j.user.ID, SessionID: ptr(sid)}
	provenance := BuildProvenance(ProvenanceInput{TurnID: j.turnID, Mode: j.mode, Branch: j.branch, Direction: j.direction, Provider: j.provider, SessionID: ptr(sid), UserPrompt: j.userPrompt, References: j.offered, Citations: out.Citations, Brand: j.brand, RuleKeys: j.ruleKeys, Selection: j.selection})
	message := fmt.Sprintf("Design assist (%s)", j.mode)
	if out.Message != nil {
		message = *out.Message
	}
	var version designhall.DesignVersion
	var e error
	created := true
	if j.branch != "main" {
		run, k, ok := designhall.ParseVariantBranch(j.branch)
		if !ok {
			return turnOutcome{}, invalid("invalid internal design variant branch")
		}
		version, e = s.CommitVariant(ctx, j.artifact, p.doc, run, k, j.baseVersion, author, message, provenance)
	} else {
		fresh, x := s.Store().RequireArtifact(ctx, j.artifact.ID)
		if x != nil {
			return turnOutcome{}, x
		}
		base := ""
		if j.baseVersion != nil {
			base = *j.baseVersion
		}
		saved, x := s.CommitBytes(ctx, fresh, p.doc, designhall.SaveOptions{Base: &base, Kind: "agent", Author: author, Message: message, Provenance: provenance, Validate: true, Change: "content"})
		if x == nil {
			version, created = saved.Version, saved.Created
		} else {
			var domain core.Error
			if errors.As(x, &domain) && domain.Kind == core.Conflict {
				out.Status = "conflict"
				out.Error = ptr("the design changed while the agent worked — its draft was kept as a variant instead of replacing your edits")
				version, e = s.CommitVariant(ctx, fresh, p.doc, j.turnID, 1, j.baseVersion, author, message, provenance)
				if e == nil {
					t.restore(ctx)
				}
			} else {
				e = x
			}
		}
	}
	if e != nil {
		return turnOutcome{}, e
	}
	if !created {
		return out, nil
	}
	if out.Status != "conflict" {
		out.Status = "done"
	}
	out.VersionID = ptr(version.ID)
	cited := []string{}
	for _, c := range out.Citations.Cited {
		cited = append(cited, c.ArtifactID)
	}
	payload, _ := orderedjson.Marshal(fields("turn_id", j.turnID, "mode", string(j.mode), "branch", version.Branch, "direction", j.direction, "provider", j.provider, "cited", cited, "offered", len(j.offered), "unverified", len(out.Citations.Unverified)))
	_, _ = s.RecordSignal(ctx, j.artifact, designhall.SignalInput{ArtifactID: j.artifact.ID, Kind: "agent_draft", VersionID: ptr(version.ID), ActorKind: ptr("agent"), SessionID: ptr(sid), Payload: ptr(json.RawMessage(payload))}, author)
	if version.Branch == "main" {
		for _, c := range out.Citations.Cited {
			raw, _ := orderedjson.Marshal(fields("via", "design_assist", "label", c.Label, "cited_in_version", version.ID))
			_, _ = s.CreateLink(ctx, j.artifact, designhall.CreateLinkInput{Rel: "references", DstKind: "artifact", DstID: c.ArtifactID, Policy: ptr("pinned"), PinnedVersionID: copyPtr(c.VersionID), Meta: raw}, author)
		}
	}
	return out, nil
}

// The production job always delegates to the existing concrete owned turn
// service. It has no injectable successful provider callback or print runner.
type ownedTurnRunner struct{ runs *agentrun.Service }

func (o ownedTurnRunner) RunAgentTurn(ctx context.Context, turn agentrun.AgentTurn) (agentrun.TurnResult, error) {
	return o.runs.RunOwnedAgentTurn(ctx, turn)
}
func (o ownedTurnRunner) KillSession(ctx context.Context, id string) error {
	return o.runs.KillSession(ctx, id)
}

var _ agentrun.AssistTarget[proposal, turnOutcome] = (*designTurn)(nil)

func (r *Runtime) runJob(ctx context.Context, job turnJob, claim *agentrun.AssistClaim) Turn {
	target := newDesignTurn(job)
	defer target.close()
	ran := agentrun.RunAssistJob(ctx, ownedTurnRunner{r.o.Runs}, target, claim)
	partial := target.partialOutcome()
	out := emptyOutcome()
	switch ran.Kind {
	case agentrun.AssistApplied:
		out = *ran.Applied
	case agentrun.AssistStopped:
		target.restore(ctx)
		out.Status = "failed"
		out.Error = ptr("the agent turn was stopped")
	case agentrun.AssistFailed:
		target.restore(ctx)
		out = partial
		out.Status = "failed"
		message := ran.Err.Error()
		var domain core.Error
		if (ran.Stage == agentrun.AssistParse || ran.Stage == agentrun.AssistDeadline) && errors.As(ran.Err, &domain) && (domain.Kind == core.Invalid || domain.Kind == core.Upstream) {
			message = domain.Detail
		}
		out.Error = &message
	}
	updated := r.registry.update(job.artifact.ID, job.turnID, func(t *Turn) {
		t.Status = out.Status
		if ran.SessionID != nil {
			t.SessionID = copyPtr(ran.SessionID)
		}
		t.VersionID = copyPtr(out.VersionID)
		t.Cited = cloneCited(out.Citations.Cited)
		t.UnverifiedCitations = append([]string{}, out.Citations.Unverified...)
		t.Findings = cloneOutcome(out).Findings
		t.Message = copyPtr(out.Message)
		t.Error = copyPtr(out.Error)
		t.FinishedAt = ptr(chronotime.Now())
	})
	if updated == nil {
		t := newTurn(job.turnID, job.artifact, job.mode, job.branch, job.direction, job.provider, job.baseVersion, job.offered, nil)
		t.Status = out.Status
		t.SessionID = copyPtr(ran.SessionID)
		t.VersionID = copyPtr(out.VersionID)
		t.Cited = cloneCited(out.Citations.Cited)
		t.UnverifiedCitations = append([]string{}, out.Citations.Unverified...)
		t.Findings = cloneOutcome(out).Findings
		t.TeamRules = append([]string{}, job.ruleKeys...)
		t.Message = copyPtr(out.Message)
		t.Error = copyPtr(out.Error)
		t.FinishedAt = ptr(chronotime.Now())
		updated = &t
	}
	r.emitTurn(*updated)
	return *updated
}
