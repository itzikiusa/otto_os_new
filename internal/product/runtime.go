package product

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"otto/internal/contextengine"
	"otto/internal/productrepo"
	"otto/internal/sessionmanager"
	"otto/internal/skills"
	"path/filepath"
	"strings"
)

type RuntimeOptions struct {
	Service       *Service
	Host          *AgentHost
	Library       *contextengine.Library
	Home, TempDir string
}

// Runtime borrows the concrete host and service; it owns accepted Product jobs
// only. Close must finish before the manager, Turns, event bus or store close.
// Caller-disconnected accepted jobs remain reachable through this same owner.
type Runtime struct {
	options RuntimeOptions
	tasks   *studioTasks
	trust   *sessionmanager.TrustStore
}

func NewRuntime(o RuntimeOptions) (*Runtime, error) {
	if o.Service == nil || o.Host == nil || o.Service.repo != o.Host.options.Repository || o.Library == nil {
		return nil, errors.New("product runtime requires actual same repository service, agent host and context library")
	}
	if !o.Host.options.Manager.UsesHome(o.Home) {
		return nil, errors.New("product runtime trust home must match actual manager home")
	}
	if !filepath.IsAbs(o.Home) || !filepath.IsAbs(o.TempDir) {
		return nil, errors.New("product runtime requires host-resolved absolute home and temp directory")
	}
	return &Runtime{options: o, tasks: newStudioTasks(), trust: sessionmanager.NewTrustStore(o.Home)}, nil
}
func (r *Runtime) Close(ctx context.Context) error { return r.tasks.Close(ctx) }
func (r *Runtime) skillBody(name string) string {
	if s := r.options.Library.GetSkill(name); s != nil {
		return s.Body
	}
	body, _ := skills.ProductBody(name)
	return body
}
func (r *Runtime) storyContextMD(ctx context.Context, id, title string, focus *string) string {
	md, e := r.options.Service.BuildAgentContext(ctx, id, focus)
	if e == nil {
		return md
	}
	slog.Warn("product context fallback", "error", e)
	body := ""
	if v, e := r.options.Service.repo.LatestSourceVersion(ctx, id); e == nil && v != nil {
		body = v.BodyMD
	}
	return "# " + title + "\n\n## Story\n\n" + body + "\n"
}
func (r *Runtime) appendAnswersAndSummary(ctx context.Context, id, md string) string {
	questions, _ := r.options.Service.repo.ListQuestions(ctx, id)
	first := true
	for _, q := range questions {
		if q.Status != "answered" {
			continue
		}
		if first {
			md += "\n## Answered Questions\n\n"
			first = false
		}
		md += "**Q:** " + q.Text + "\n"
		if q.Answer != nil && strings.TrimSpace(*q.Answer) != "" {
			md += "**A:** " + *q.Answer + "\n"
		}
		md += "\n"
	}
	rows, _ := r.options.Service.repo.ListAnalyses(ctx, id)
	var latest *productrepo.ProductAnalysis
	for i := range rows {
		if latest == nil || !rows[i].CreatedAt.Before(latest.CreatedAt) {
			latest = &rows[i]
		}
	}
	if latest != nil && strings.TrimSpace(latest.Summary) != "" {
		md += "\n## Analysis Summary\n\n" + latest.Summary + "\n"
	}
	return md
}
func storyWork(id string) json.RawMessage {
	raw, _ := json.Marshal(map[string]any{"story_id": id, "origin": "product"})
	return raw
}
