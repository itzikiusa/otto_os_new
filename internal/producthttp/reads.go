package producthttp

import (
	"net/http"
	"otto/internal/auth"
	"otto/internal/httpjson"
	"otto/internal/productrepo"
	"otto/internal/rustutf8"
	"strconv"
	"strings"
)

type relatedQuery struct {
	summary, active         bool
	limit, maxMatches       uint64
	cursor, needle, section *string
}

func queryText(raw string) string {
	var b strings.Builder
	for i := 0; i < len(raw); i++ {
		switch {
		case raw[i] == '+':
			b.WriteByte(' ')
		case raw[i] == '%' && i+2 < len(raw):
			n, e := strconv.ParseUint(raw[i+1:i+3], 16, 8)
			if e == nil {
				b.WriteByte(byte(n))
				i += 2
			} else {
				b.WriteByte(raw[i])
			}
		default:
			b.WriteByte(raw[i])
		}
	}
	return rustutf8.Lossy([]byte(b.String()))
}
func readQuery(w http.ResponseWriter, r *http.Request, name string) (relatedQuery, bool) {
	q := relatedQuery{limit: 50, maxMatches: 5000}
	if name == "transcript-search" {
		q.limit = 100
	}
	fields := map[string]bool{}
	if name == "learnings" {
		fields["active"] = true
	}
	if name == "events" {
		fields["section"] = true
	}
	if name == "transcripts" || name == "transcript-search" {
		for _, k := range []string{"summary", "limit", "cursor", "q", "max_matches"} {
			fields[k] = true
		}
	}
	seen := map[string]bool{}
	bad := func(message string) (relatedQuery, bool) {
		httpjson.Text(w, 400, "Failed to deserialize query string: "+message)
		return q, false
	}
	for _, pair := range strings.Split(r.URL.RawQuery, "&") {
		k, v, _ := strings.Cut(pair, "=")
		k = queryText(k)
		if !fields[k] {
			continue
		}
		if seen[k] {
			return bad("duplicate field `" + k + "`")
		}
		seen[k] = true
		v = queryText(v)
		switch k {
		case "section":
			q.section = &v
		case "cursor":
			q.cursor = &v
		case "q":
			q.needle = &v
		case "summary", "active":
			if v != "true" && v != "false" {
				return bad(k + ": provided string was not `true` or `false`")
			}
			if k == "active" {
				q.active = v == "true"
			} else {
				q.summary = v == "true"
			}
		case "limit", "max_matches":
			n, e := strconv.ParseUint(strings.TrimPrefix(v, "+"), 10, 64)
			if e != nil {
				message := "invalid digit found in string"
				if v == "" {
					message = "cannot parse integer from empty string"
				} else if ne, ok := e.(*strconv.NumError); ok && ne.Err == strconv.ErrRange {
					message = "number too large to fit in target type"
				}
				return bad(k + ": " + message)
			}
			if k == "limit" {
				q.limit = n
			} else {
				q.maxMatches = n
			}
		}
	}
	return q, true
}
func (h *Handler) readRelated(r *http.Request, actor auth.Context, name string, p map[string]string, q relatedQuery) (any, error) {
	ctx := r.Context()
	sid := p["sid"]
	var value any
	var e error
	switch name {
	case "version":
		v, err := h.o.Repository.GetVersion(ctx, p["vid"])
		if err != nil {
			return nil, err
		}
		sid = v.StoryID
		value = v
	case "analysis":
		v, err := h.o.Repository.GetAnalysis(ctx, p["aid"])
		if err != nil {
			return nil, err
		}
		sid = v.StoryID
		value = v
	case "transcript":
		sid, e = h.o.Repository.TranscriptStoryID(ctx, p["trid"])
		if e != nil {
			return nil, e
		}
	}
	story, e := h.o.Repository.GetStory(ctx, sid)
	if e != nil {
		return nil, e
	}
	if e = h.roles.Check(ctx, actor.EffectiveUser, story.WorkspaceID, auth.Viewer); e != nil {
		return nil, e
	}
	switch name {
	case "version":
		return value, nil
	case "analysis":
		agents, err := h.o.Repository.ListAnalysisAgents(ctx, p["aid"])
		if err != nil {
			return nil, err
		}
		return struct {
			Analysis productrepo.ProductAnalysis        `json:"analysis"`
			Agents   []productrepo.ProductAnalysisAgent `json:"agents"`
		}{value.(productrepo.ProductAnalysis), agents}, nil
	case "versions":
		return h.o.Repository.ListVersions(ctx, sid)
	case "analyses":
		return h.o.Repository.ListAnalyses(ctx, sid)
	case "questions":
		return h.o.Repository.ListQuestions(ctx, sid)
	case "notes":
		return h.o.Repository.ListNotes(ctx, sid)
	case "events":
		return h.o.Repository.ListEvents(ctx, sid, q.section)
	case "testcases":
		runs, err := h.o.Repository.ListTestcaseRuns(ctx, sid)
		if err != nil {
			return nil, err
		}
		ids := make([]string, len(runs))
		for i, run := range runs {
			ids[i] = run.ID
		}
		byRun, err := h.o.Repository.ListTestcasesForRuns(ctx, ids)
		if err != nil {
			return nil, err
		}
		type runDetail struct {
			Run   productrepo.ProductTestcaseRun `json:"run"`
			Cases []productrepo.ProductTestcase  `json:"cases"`
		}
		details := make([]runDetail, 0, len(runs))
		for _, run := range runs {
			cases := byRun[run.ID]
			if cases == nil {
				cases = []productrepo.ProductTestcase{}
			}
			details = append(details, runDetail{run, cases})
		}
		return details, nil
	case "inject":
		return h.o.Service.BuildInjectBundle(ctx, sid)
	case "transcripts":
		if q.summary {
			return h.o.Repository.TranscriptSummaries(ctx, sid, q.limit, q.cursor)
		}
		return h.o.Repository.ListTranscripts(ctx, sid)
	case "transcript-search":
		needle := ""
		if q.needle != nil {
			needle = *q.needle
		}
		return h.o.Repository.SearchTranscriptsWithBatch(ctx, sid, needle, q.limit, q.maxMatches, q.cursor, h.o.CountMatches, h.o.CountBatchMatches)
	case "transcript":
		return h.o.Repository.GetTranscript(ctx, p["trid"])
	}
	panic("unregistered Product read route")
}
