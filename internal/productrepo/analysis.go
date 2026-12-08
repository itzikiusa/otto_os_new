package productrepo

import (
	"context"
	"otto/internal/chronotime"
	"otto/internal/core"
)

const analysisColumns = `id,story_id,source_version_id,status,summary,created_by,created_at,finished_at`
const agentColumns = `id,analysis_id,name,skill,provider,model,status,findings_json,error,session_id,started_at,finished_at,resume_count`

func optionalTime(s *string) (*chronotime.Time, error) {
	if s == nil {
		return nil, nil
	}
	v, e := timestamp(*s)
	if e != nil {
		return nil, e
	}
	return &v, nil
}
func timeText(t *chronotime.Time) *string {
	if t == nil {
		return nil
	}
	v := t.RFC3339()
	return &v
}
func scanAnalysis(row rowScanner, label string) (v ProductAnalysis, e error) {
	var created string
	var finished *string
	e = row.Scan(&v.ID, &v.StoryID, &v.SourceVersionID, &v.Status, &v.Summary, &v.CreatedBy, &created, &finished)
	if e != nil {
		return v, dbError(label, e)
	}
	v.CreatedAt, e = timestamp(created)
	if e != nil {
		return v, e
	}
	v.FinishedAt, e = optionalTime(finished)
	return
}
func scanAgent(row rowScanner, label string) (v ProductAnalysisAgent, e error) {
	var started, finished *string
	e = row.Scan(&v.ID, &v.AnalysisID, &v.Name, &v.Skill, &v.Provider, &v.Model, &v.Status, &v.FindingsJSON, &v.Error, &v.SessionID, &started, &finished, &v.ResumeCount)
	if e != nil {
		return v, dbError(label, e)
	}
	v.StartedAt, e = optionalTime(started)
	if e != nil {
		return v, e
	}
	v.FinishedAt, e = optionalTime(finished)
	return
}
func (r *Repository) CreateAnalysis(ctx context.Context, a NewAnalysis) (ProductAnalysis, error) {
	id := core.NewID()
	e := r.write(ctx, "create analysis", `INSERT INTO product_analyses(id,story_id,source_version_id,status,summary,created_by,created_at,finished_at) VALUES(?,?,?,?,'',?,?,NULL)`, id, a.StoryID, a.SourceVersionID, a.Status, a.CreatedBy, chronotime.Now().RFC3339())
	if e != nil {
		return ProductAnalysis{}, e
	}
	return r.GetAnalysis(ctx, id)
}
func (r *Repository) GetAnalysis(ctx context.Context, id string) (ProductAnalysis, error) {
	return scanAnalysis(r.store.Reader.QueryRowContext(ctx, `SELECT `+analysisColumns+` FROM product_analyses WHERE id=?`, id), "get analysis")
}
func (r *Repository) SetAnalysisStatus(ctx context.Context, id, status string, summary *string, finished bool) error {
	v, e := r.GetAnalysis(ctx, id)
	if e != nil {
		return e
	}
	assign(&v.Summary, summary)
	f := timeText(v.FinishedAt)
	if finished {
		s := chronotime.Now().RFC3339()
		f = &s
	}
	return r.write(ctx, "set analysis status", `UPDATE product_analyses SET status=?,summary=?,finished_at=?,created_at=created_at WHERE id=?`, status, v.Summary, f, id)
}
func (r *Repository) ListAnalyses(ctx context.Context, story string) ([]ProductAnalysis, error) {
	return queryList(ctx, r, "list analyses", `SELECT `+analysisColumns+` FROM product_analyses WHERE story_id=? ORDER BY created_at DESC`, scanAnalysis, story)
}
func (r *Repository) ListRunningAnalyses(ctx context.Context) ([]ProductAnalysis, error) {
	return queryList(ctx, r, "list running analyses", `SELECT `+analysisColumns+` FROM product_analyses WHERE status='running'`, scanAnalysis)
}
func (r *Repository) AddAnalysisAgent(ctx context.Context, a NewAnalysisAgent) (ProductAnalysisAgent, error) {
	id := core.NewID()
	e := r.write(ctx, "add analysis agent", `INSERT INTO product_analysis_agents(id,analysis_id,name,skill,provider,model,status,findings_json,error,session_id,started_at,finished_at) VALUES(?,?,?,?,?,?,?,NULL,NULL,?,NULL,NULL)`, id, a.AnalysisID, a.Name, a.Skill, a.Provider, a.Model, a.Status, a.SessionID)
	if e != nil {
		return ProductAnalysisAgent{}, e
	}
	return r.GetAnalysisAgent(ctx, id)
}
func (r *Repository) GetAnalysisAgent(ctx context.Context, id string) (ProductAnalysisAgent, error) {
	return scanAgent(r.store.Reader.QueryRowContext(ctx, `SELECT `+agentColumns+` FROM product_analysis_agents WHERE id=?`, id), "get analysis agent")
}
func (r *Repository) SetAgentSession(ctx context.Context, id, session string) error {
	return r.write(ctx, "set agent session", `UPDATE product_analysis_agents SET session_id=? WHERE id=?`, session, id)
}
func (r *Repository) SetAgentStatus(ctx context.Context, id, status string, findings, problem *string, finished bool) error {
	v, e := r.GetAnalysisAgent(ctx, id)
	if e != nil {
		return e
	}
	if findings != nil {
		v.FindingsJSON = findings
	}
	if problem != nil {
		v.Error = problem
	}
	f := timeText(v.FinishedAt)
	if finished {
		s := chronotime.Now().RFC3339()
		f = &s
	}
	return r.write(ctx, "set agent status", `UPDATE product_analysis_agents SET status=?,findings_json=?,error=?,started_at=?,finished_at=? WHERE id=?`, status, v.FindingsJSON, v.Error, timeText(v.StartedAt), f, id)
}
func (r *Repository) ListAnalysisAgents(ctx context.Context, analysis string) ([]ProductAnalysisAgent, error) {
	return queryList(ctx, r, "list analysis agents", `SELECT `+agentColumns+` FROM product_analysis_agents WHERE analysis_id=? ORDER BY rowid`, scanAgent, analysis)
}
func (r *Repository) ListUnfinishedAgents(ctx context.Context) ([]ProductAnalysisAgent, error) {
	return queryList(ctx, r, "list unfinished agents", `SELECT `+agentColumns+` FROM product_analysis_agents WHERE status IN('running','waiting') ORDER BY rowid`, scanAgent)
}
func (r *Repository) BumpResumeCount(ctx context.Context, id string) error {
	return r.write(ctx, "bump resume count", `UPDATE product_analysis_agents SET resume_count=resume_count+1 WHERE id=?`, id)
}
