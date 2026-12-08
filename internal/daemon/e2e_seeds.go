package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/gin-gonic/gin"
	"net/http"
	"net/url"
	"otto/internal/agentpolicy"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/findingmodel"
	"otto/internal/findingsrepo"
	"otto/internal/httpjson"
	"otto/internal/orderedjson"
	"otto/internal/review"
	"otto/internal/rustdebug"
	"otto/internal/serdejson"
	"otto/internal/state"
	"strings"
	"unicode/utf8"
)

var e2eSeedRoutes = []authRoute{
	{"/api/v1/workspaces/:id/__e2e/review", []string{"POST"}},
	{"/api/v1/workspaces/:id/__e2e/findings", []string{"POST"}},
}

// The captured boot environment is the only switch. Merely constructing the
// application never seeds records or creates an execution session.
func e2eSeedsEnabled(environment []string) bool {
	for _, item := range environment {
		if value, ok := strings.CutPrefix(item, "OTTO_E2E="); ok {
			if !utf8.ValidString(value) {
				return false
			}
			value = strings.TrimSpace(value)
			return value == "1" || strings.EqualFold(value, "true")
		}
	}
	return false
}
func seedRequired(name string) serdejson.Field {
	return serdejson.Field{Name: name, Kind: serdejson.String, Required: true}
}
func seedOptional(name string, kind serdejson.Kind) serdejson.Field {
	return serdejson.Field{Name: name, Kind: kind, Nullable: true, Default: true}
}
func seedString(name string) serdejson.Field { return seedOptional(name, serdejson.String) }

var seedAgentSchema = review.AgentStateJSONSchema()
var seedStringElement = serdejson.Field{Kind: serdejson.String}
var seedAgentElement = serdejson.Field{Kind: serdejson.Struct, Schema: &seedAgentSchema}
var seedReviewSchema = serdejson.Schema{Name: "SeedReviewReq", Fields: []serdejson.Field{
	seedRequired("repo_id"), seedOptional("pr_number", serdejson.Uint64),
	{Name: "agents", Kind: serdejson.Array, Element: &seedAgentElement, Nullable: true, Default: true},
	{Name: "prompts", Kind: serdejson.Array, Element: &seedStringElement, Nullable: true, Default: true}, seedString("diff"), seedString("status"),
}}
var seedFindingSchema = serdejson.Schema{Name: "SeedReq", Fields: []serdejson.Field{
	seedRequired("review_id"), seedRequired("repo_id"), seedOptional("pr_number", serdejson.Uint64), seedString("path"), seedOptional("line", serdejson.Int64), seedOptional("line_end", serdejson.Int64),
	{Name: "severity", Kind: serdejson.String, Default: true}, seedString("category"),
	{Name: "title", Kind: serdejson.String, Default: true}, {Name: "body", Kind: serdejson.String, Default: true}, {Name: "evidence", Kind: serdejson.String, Default: true}, {Name: "reasoning", Kind: serdejson.String, Default: true},
	seedString("suggested_fix"), seedString("status"), seedString("linked_commit"), seedString("linked_test"), seedOptional("requires_human_approval", serdejson.Bool),
}}

// These leaves borrow the existing manual HTTP admission/IO lifetime and the
// actual Review repository. They deliberately add no workspace role predicate:
// the source test-support routes are policy-exempt after general admission.
func mountE2ESeeds(router *gin.Engine, store *state.Store, tokens *auth.Repo, policy authRoutePolicy, owner *reviewRuntime, environment []string) error {
	if store == nil || owner == nil || owner.repo == nil || !owner.repo.UsesStore(store) || tokens == nil || !tokens.UsesStore(store) {
		return fmt.Errorf("E2E seeds require actual shared Review and authentication state")
	}
	enabled := e2eSeedsEnabled(environment)
	findings := findingsrepo.New(store)
	events := findingsrepo.NewEvents(store)
	resolve := memoryHTTPResolve(tokens)
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a, e := resolve(r)
		if e != nil {
			WriteProblem(w, e)
			return
		}
		if !scratchPathAllowed(r.URL.EscapedPath()) {
			w.WriteHeader(404)
			return
		}
		if a.MCPOnly {
			WriteProblem(w, forbidden("mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted"))
			return
		}
		if !agentpolicy.ReadOnlyRouteAllowed(r.Method, r.URL.EscapedPath()) {
			if e = policy.managedWrite(r, a); e != nil {
				WriteProblem(w, e)
				return
			}
		}
		if a.Scope != nil {
			detail := "share token is scoped to a single session"
			if a.Scope.OTPPending {
				detail = "share requires email-OTP verification"
			}
			WriteProblem(w, forbidden(detail))
			return
		}
		pieces := strings.Split(r.URL.EscapedPath(), "/")
		ws, e := url.PathUnescape(pieces[4])
		if e != nil || !utf8.ValidString(ws) {
			httpjson.Text(w, 400, "Invalid URL: Invalid UTF-8 in `ws`")
			return
		}
		schema := seedReviewSchema
		if pieces[6] == "findings" {
			schema = seedFindingSchema
		}
		fields, ok := httpjson.Decode(w, r, schema)
		if !ok {
			return
		}
		if !enabled {
			WriteProblem(w, core.Error{Kind: core.NotFound, Detail: "not found"})
			return
		}
		var result any
		if pieces[6] == "review" {
			result, e = seedReview(r.Context(), owner.repo, fields)
		} else {
			result, e = seedFinding(r.Context(), findings, events, a, ws, fields)
		}
		if e != nil {
			WriteProblem(w, e)
			return
		}
		raw, e := orderedjson.Marshal(result)
		if e != nil {
			WriteProblem(w, e)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(200)
		_, _ = w.Write(raw)
	})
	for _, route := range e2eSeedRoutes {
		router.POST(route.path, gin.WrapH(handler))
	}
	return nil
}
func seedNumber[T uint64 | int64](fields map[string]json.RawMessage, key string) *T {
	raw, ok := fields[key]
	if !ok || strings.TrimSpace(string(raw)) == "null" {
		return nil
	}
	var value T
	_ = json.Unmarshal(raw, &value)
	return &value
}
func seedReview(ctx context.Context, repo *review.Repository, fields map[string]json.RawMessage) (review.Review, error) {
	var zero review.Review
	pr := uint64(0)
	if p := seedNumber[uint64](fields, "pr_number"); p != nil {
		pr = *p
	}
	row, e := repo.CreateReview(ctx, *httpjson.StringField(fields, "repo_id"), pr)
	if e != nil {
		return zero, e
	}
	if raw, present := fields["agents"]; present && strings.TrimSpace(string(raw)) != "null" {
		agents, err := seedAgents(raw)
		if err != nil {
			return zero, err
		}
		if e = repo.SetAgents(ctx, row.ID, agents); e != nil {
			return zero, e
		}
	}
	if raw, present := fields["prompts"]; present && strings.TrimSpace(string(raw)) != "null" {
		var prompts []string
		_ = json.Unmarshal(raw, &prompts)
		for i, p := range prompts {
			if e = repo.SetAgentPrompt(ctx, row.ID, uint64(i), p); e != nil {
				return zero, e
			}
		}
	}
	if diff := httpjson.StringField(fields, "diff"); diff != nil {
		if e = repo.SetDiff(ctx, row.ID, *diff); e != nil {
			return zero, e
		}
	}
	if status := httpjson.StringField(fields, "status"); status != nil {
		value := review.ReviewStatus(*status)
		switch value {
		case review.ReviewRunning, review.ReviewDone, review.ReviewError, review.ReviewCancelled:
		default:
			return zero, core.Error{Kind: core.Invalid, Detail: "unknown review status " + rustdebug.Quote(*status)}
		}
		if e = repo.SetStatus(ctx, row.ID, value, nil); e != nil {
			return zero, e
		}
	}
	return repo.GetReview(ctx, row.ID)
}
func seedDefault(fields map[string]json.RawMessage, key, value string) string {
	if s := httpjson.StringField(fields, key); s != nil {
		return *s
	}
	return value
}
func seedFinding(ctx context.Context, repo *findingsrepo.Repository, events *findingsrepo.Events, a auth.Context, ws string, fields map[string]json.RawMessage) (findingmodel.Finding, error) {
	reviewID := *httpjson.StringField(fields, "review_id")
	repoID := *httpjson.StringField(fields, "repo_id")
	title := seedDefault(fields, "title", "Seeded finding")
	body := seedDefault(fields, "body", "Seeded body")
	who := a.EffectiveUser.DisplayName
	if strings.TrimSpace(who) == "" {
		who = a.EffectiveUser.ID
	}
	pr := seedNumber[uint64](fields, "pr_number")
	prValue := uint64(0)
	if pr != nil {
		prValue = *pr
	}
	path, category := httpjson.StringField(fields, "path"), httpjson.StringField(fields, "category")
	produced := "e2e"
	nf := findingsrepo.NewFinding{ReviewID: reviewID, WorkspaceID: ws, RepoID: repoID, PRNumber: pr, Path: path, Line: seedNumber[int64](fields, "line"), LineEnd: seedNumber[int64](fields, "line_end"), Severity: seedDefault(fields, "severity", "high"), Category: category, Title: title, Body: body, Evidence: seedDefault(fields, "evidence", "seeded evidence"), AgentReasoningSummary: seedDefault(fields, "reasoning", "seeded reasoning"), SuggestedFix: httpjson.StringField(fields, "suggested_fix"), ProducedByAgent: &produced, Reviewer: who, Fingerprint: findingsrepo.ComputeFingerprint(repoID, prValue, path, category, title+"-"+body+"-"+core.NewID()), RunID: reviewID}
	f, _, e := repo.Upsert(ctx, nf)
	if e != nil {
		return f, e
	}
	open := "open"
	_, _ = events.Append(ctx, f.ID, ws, "created", "e2e", nil, &open, json.RawMessage(`{}`))
	commit, test, approval := httpjson.StringField(fields, "linked_commit"), httpjson.StringField(fields, "linked_test"), httpjson.BoolField(fields, "requires_human_approval")
	if commit != nil || test != nil || approval != nil {
		f, e = repo.SetFields(ctx, f.ID, findingsrepo.FindingPatch{LinkedCommit: commit, LinkedTest: test, RequiresHumanApproval: approval})
		if e != nil {
			return f, e
		}
	}
	if raw := httpjson.StringField(fields, "status"); raw != nil {
		if target, ok := findingmodel.ParseStatus(*raw); ok {
			steps := []findingmodel.FindingStatus{}
			switch target {
			case findingmodel.StatusAccepted, findingmodel.StatusFalsePositive, findingmodel.StatusWaived:
				steps = append(steps, target)
			case findingmodel.StatusFixed, findingmodel.StatusVerified:
				steps = append(steps, findingmodel.StatusAccepted, target)
			}
			f, e = repo.GetFull(ctx, f.ID)
			if e != nil {
				return f, e
			}
			for _, step := range steps {
				f, e = repo.SetStatus(ctx, f.ID, step, who)
				if e != nil {
					return f, e
				}
			}
		}
	}
	return f, nil
}

// Project only known typed fields before materializing Go DTOs. Unknown Serde
// IgnoredAny values may exceed encoding/json's nesting limit or contain lone
// surrogate escapes; neither should leak into Go's raw-message validation.
func seedProjectSequence(raw []byte, schema serdejson.Schema, nested bool) ([]json.RawMessage, error) {
	out := []json.RawMessage{}
	rest := strings.TrimSpace(string(raw))
	rest = strings.TrimSpace(rest[1:])
	for !strings.HasPrefix(rest, "]") {
		fields, n, e := serdejson.DecodePrefix([]byte(rest), schema)
		if e != nil {
			return nil, e
		}
		if nested {
			if findings, present := fields["findings"]; present {
				values, err := seedProjectSequence(findings, review.FindingJSONSchema(), false)
				if err != nil {
					return nil, err
				}
				encoded, err := json.Marshal(values)
				if err != nil {
					return nil, err
				}
				fields["findings"] = encoded
			}
		}
		encoded, err := json.Marshal(fields)
		if err != nil {
			return nil, err
		}
		out = append(out, encoded)
		rest = strings.TrimSpace(rest[n:])
		if strings.HasPrefix(rest, ",") {
			rest = strings.TrimSpace(rest[1:])
		}
	}
	return out, nil
}
func seedAgents(raw []byte) ([]review.AgentState, error) {
	projected, e := seedProjectSequence(raw, seedAgentSchema, true)
	if e != nil {
		return nil, e
	}
	agents := make([]review.AgentState, len(projected))
	for i, item := range projected {
		if e = json.Unmarshal(item, &agents[i]); e != nil {
			return nil, e
		}
	}
	return agents, nil
}
