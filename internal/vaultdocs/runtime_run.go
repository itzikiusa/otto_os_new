package vaultdocs

import (
	"context"
	"fmt"
	"os"
	"otto/internal/agentrun"
	"otto/internal/contextengine"
	"otto/internal/identity"
	"otto/internal/transcript"
	"otto/internal/vault"
	"otto/internal/workspaces"
	"sort"
	"strings"
	"unicode/utf8"
)

func (s *Service) notePaths(ctx context.Context, id int64) map[string]struct{} {
	paths := map[string]struct{}{}
	notes, e := s.vault.Store().AllNotes(ctx, id)
	if e != nil {
		s.logger.Warn("vault_docs: all_notes failed", "vault", id, "error", e)
		return paths
	}
	for _, n := range notes {
		paths[n.Path] = struct{}{}
	}
	return paths
}
func resolveWritten(path string, before, after map[string]struct{}, targetDir string) []string {
	reported := []string{}
	if raw, e := os.ReadFile(path); e == nil && utf8.Valid(raw) {
		if paths, ok := ParseResults(string(raw)); ok {
			for _, p := range paths {
				if _, exists := after[p]; exists {
					reported = append(reported, p)
				}
			}
		}
	}
	if len(reported) > 0 {
		return reported
	}
	return WrittenFallback(before, after, targetDir)
}
func (s *Service) runDocs(ws workspaces.Workspace, user identity.User, v vault.VaultRec, runID, prompt, targetDir string, writers []writerSpec, summarizer writerSpec, requestedSkills []string) {
	snapshot, ok := s.snapshot(runID)
	if !ok {
		return
	}
	ctx := s.runContext(runID)
	cancel, _ := s.runControl(runID)
	reviewConfig := snapshot.Review
	m := len(writers)
	// Distinct ULIDs can share their first eight timestamp characters. Runtime
	// draft ownership uses the complete run ID; the pure legacy prompt helper
	// still accepts its caller's supplied key for compatibility.
	draftRunID := runID
	resultsPath := transcript.JoinPath(s.tempDir, "otto-vaultdocs-"+runID+".json")
	if e := runtimeCreateArtifact(resultsPath); e != nil {
		s.finishRun(runID, "error", runtimeErrorString(runtimeArtifactError("create author output", e)))
		s.finalizeRun(context.Background(), runID)
		return
	}
	defer os.Remove(resultsPath)
	trusted := map[string]bool{}
	providers := []string{}
	for _, w := range writers {
		providers = append(providers, w.provider)
	}
	providers = append(providers, summarizer.provider)
	for _, r := range reviewConfig.Reviewers {
		providers = append(providers, r.Provider)
	}
	for _, provider := range providers {
		if !trusted[provider] {
			trusted[provider] = true
			if e := s.trust.Ensure(provider, v.RootPath); e != nil {
				s.logger.Warn("vault_docs: trust update failed", "provider", provider, "error", e)
			}
		}
	}
	_ = s.vault.Scan(ctx, v.ID)
	before := s.notePaths(ctx, v.ID)
	authorSkills := append([]string(nil), requestedSkills...)
	if v.OKF && !runtimeContains(authorSkills, "okf-authoring") {
		authorSkills = append(authorSkills, "okf-authoring")
	}
	stagedSkills := append([]string(nil), authorSkills...)
	for _, r := range reviewConfig.Reviewers {
		if !runtimeContains(stagedSkills, r.Skill) {
			stagedSkills = append(stagedSkills, r.Skill)
		}
	}
	var bundle *contextengine.StagedSkillPackages
	if len(stagedSkills) > 0 {
		bundle = contextengine.StageSkillPackagesAtWithHome(s.library, stagedSkills, transcript.JoinPath(s.contextRoot, "vault-docs-skills", runID), s.sourceHome)
	}
	fallback := SkillFallbacksWithHome(s.library, authorSkills, s.sourceHome)
	ctl := s.writerControl(runID)
	slots := make([]agentrun.Reviewer[struct{}], 0, m)
	for i, w := range writers {
		guidance := SkillGuidance(w.provider, bundle, authorSkills, fallback)
		var finalResults *string
		if m == 1 {
			finalResults = &resultsPath
		}
		writerPrompt := BuildWriterPrompt(prompt, v.ID, i+1, m, draftRunID, targetDir, v.OKF, guidance, finalResults)
		turn := authorTurn{service: s, workspace: ws, user: user, vault: v, runID: runID, title: fmt.Sprintf("Vault docs: writer %d/%d", i+1, m), provider: w.provider, meta: authorMeta(v.ID, runID, w, bundle), prompt: writerPrompt, results: finalResults, role: authorRole{index: uint(i)}}
		slots = append(slots, turn.run)
	}
	done := agentrun.RunSlots(ctx, slots, ctl)
	anyOK := len(done) > 0
	s.withRun(runID, func(run *Run) {
		for i := range run.Agents {
			a := &run.Agents[i]
			if a.State == "pending" {
				a.State, a.Error = "error", runtimeText("retry arrived after the writers stage closed — start a new run")
			}
		}
	})
	if cancel.Load() || ctx.Err() != nil {
		s.finishRun(runID, "cancelled", nil)
		s.finalizeRun(context.Background(), runID)
		return
	}
	if m == 1 {
		_ = s.vault.Scan(ctx, v.ID)
		after := s.notePaths(ctx, v.ID)
		written := resolveWritten(resultsPath, before, after, targetDir)
		s.withRun(runID, func(run *Run) { run.Written = written })
		if anyOK {
			current, _ := s.snapshot(runID)
			var sid *string
			if len(current.Agents) > 0 {
				sid = current.Agents[0].SessionID
			}
			s.completeReviewOrFinish(ws, user, v, runID, prompt, targetDir, writers[0], sid, bundle)
		} else {
			s.finishRun(runID, "error", runtimeText("writer agent failed"))
			s.finalizeRun(context.Background(), runID)
		}
		return
	}
	_ = s.vault.Scan(ctx, v.ID)
	allAfterWriters := s.notePaths(ctx, v.ID)
	drafts := []Draft{}
	for i := 0; i < m; i++ {
		prefix := DraftDir(draftRunID, i+1) + "/"
		agentDrafts := []string{}
		for p := range allAfterWriters {
			if strings.HasPrefix(p, prefix) {
				agentDrafts = append(agentDrafts, p)
			}
		}
		sort.Strings(agentDrafts)
		for _, p := range agentDrafts {
			raw := ""
			if note, e := s.vault.Note(ctx, v.WSID, v.ID, p); e == nil {
				raw = note.Raw
			}
			drafts = append(drafts, Draft{Path: p, Content: raw})
		}
		s.withRun(runID, func(run *Run) {
			if i < len(run.Agents) {
				run.Agents[i].Drafts = agentDrafts
			}
		})
	}
	if !anyOK {
		s.withRun(runID, func(run *Run) { run.Summarizer.State = "skipped" })
		s.finishRun(runID, "error", runtimeText("all writer agents failed"))
		s.finalizeRun(context.Background(), runID)
		return
	}
	if cancel.Load() || ctx.Err() != nil {
		s.finishRun(runID, "cancelled", nil)
		s.finalizeRun(context.Background(), runID)
		return
	}
	guidance := SkillGuidance(summarizer.provider, bundle, authorSkills, fallback)
	summaryPrompt := BuildSummarizerPrompt(prompt, v.ID, m, targetDir, drafts, v.OKF, guidance, resultsPath)
	summaryTurn := authorTurn{service: s, workspace: ws, user: user, vault: v, runID: runID, title: "Vault docs: summarizer", provider: summarizer.provider, meta: authorMeta(v.ID, runID, summarizer, bundle), prompt: summaryPrompt, results: &resultsPath, role: authorRole{summarizer: true}}
	summaryCtl := *ctl
	summaryCtl.MaxAutoRetries, summaryCtl.Wait = 0, agentrun.RetryNever
	summary, _ := agentrun.SummarizeWithRetries(ctx, done, &summaryCtl, func(ctx context.Context, _ []agentrun.IndexedResult[struct{}]) (struct{}, error) {
		return summaryTurn.run(ctx)
	}, func([]agentrun.IndexedResult[struct{}]) struct{} { return struct{}{} })
	s.persist(runID)
	if summary.Error == nil && !cancel.Load() && ctx.Err() == nil {
		src := transcript.JoinPath(v.RootPath, "_drafts", "docs-run-"+draftRunID)
		trash := transcript.JoinPath(v.RootPath, ".trash")
		if e := os.MkdirAll(trash, 0755); e == nil {
			_ = moveDraftsNoReplace(src, transcript.JoinPath(trash, "docs-run-"+draftRunID))
		}
	}
	_ = s.vault.Scan(ctx, v.ID)
	after := s.notePaths(ctx, v.ID)
	written := resolveWritten(resultsPath, before, after, targetDir)
	s.withRun(runID, func(run *Run) { run.Written = written })
	if summary.Error == nil {
		current, _ := s.snapshot(runID)
		s.completeReviewOrFinish(ws, user, v, runID, prompt, targetDir, summarizer, current.Summarizer.SessionID, bundle)
	} else {
		s.finishRun(runID, "error", runtimeText("summarizer failed: "+summary.Error.Error()))
		s.finalizeRun(context.Background(), runID)
	}
}
func runtimeContains(xs []string, value string) bool {
	for _, x := range xs {
		if x == value {
			return true
		}
	}
	return false
}
