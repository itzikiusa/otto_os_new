package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"otto/internal/core"
	"otto/internal/telemetry"
)

const (
	jenkinsQueueCountTree  = "items[id]"
	jenkinsQueueDetailTree = "items[id,why,blocked,stuck,inQueueSince,task[name]]"
	jenkinsAgentCountsTree = "busyExecutors,totalExecutors,computer[offline]"
	jenkinsAgentDetailTree = "busyExecutors,totalExecutors,computer[displayName,offline,temporarilyOffline,offlineCauseReason,numExecutors,idle,assignedLabels[name]]"
	jenkinsQueueItemTree   = "id,why,blocked,stuck,inQueueSince,cancelled,task[name],executable[number]"
)

type jenkinsStatusQuery struct {
	summary     bool
	queueOffset uint64
	queueLimit  *uint64
	agentOffset uint64
	agentLimit  *uint64
}

func parseJenkinsStatusQuery(raw string) (jenkinsStatusQuery, error) {
	var query jenkinsStatusQuery
	badQuery := core.Error{Kind: core.Invalid, Detail: "invalid Jenkins status query"}
	values, err := url.ParseQuery(raw)
	if err != nil {
		return query, badQuery
	}
	if summaries, found := values["summary"]; found {
		if len(summaries) != 1 || (summaries[0] != "true" && summaries[0] != "false") {
			return query, badQuery
		}
		query.summary = summaries[0] == "true"
	}
	for _, field := range []struct {
		name   string
		offset *uint64
		limit  **uint64
	}{
		{name: "queue_offset", offset: &query.queueOffset},
		{name: "queue_limit", limit: &query.queueLimit},
		{name: "agent_offset", offset: &query.agentOffset},
		{name: "agent_limit", limit: &query.agentLimit},
	} {
		items, found := values[field.name]
		if !found {
			continue
		}
		if len(items) != 1 {
			return query, badQuery
		}
		n, err := strconv.ParseUint(items[0], 10, 64)
		if err != nil {
			return query, badQuery
		}
		if field.offset != nil {
			*field.offset = n
		} else {
			*field.limit = &n
		}
	}
	return query, nil
}

type jenkinsStatusRead struct {
	Operation   string  `json:"operation"`
	Body        string  `json:"body"`
	AgentsBody  string  `json:"agents_body"`
	QueueOffset uint64  `json:"queue_offset"`
	QueueLimit  *uint64 `json:"queue_limit"`
	AgentOffset uint64  `json:"agent_offset"`
	AgentLimit  *uint64 `json:"agent_limit"`
}

func (h *jenkinsReadHost) status(c *gin.Context) {
	query, err := parseJenkinsStatusQuery(c.Request.URL.RawQuery)
	if err != nil {
		WriteProblem(c.Writer, err)
		return
	}
	operation, queueTree, agentTree := "status", jenkinsQueueDetailTree, jenkinsAgentDetailTree
	if query.summary {
		operation, queueTree, agentTree = "status_summary", jenkinsQueueCountTree, jenkinsAgentCountsTree
	}
	h.serveJenkinsStatusRead(c, operation, func(ctx context.Context, remote jenkinsReadTarget, auth jenkinsReadCredentials, failed error) (any, error) {
		queue, agents, err := remote.getStatus(ctx, auth, queueTree, agentTree)
		if err != nil {
			return nil, err
		}
		if len(queue)+len(agents) > jenkinsWorkerFrame || !utf8.Valid(queue) || !utf8.Valid(agents) {
			return nil, failed
		}
		return jenkinsStatusRead{
			Operation: operation, Body: string(queue), AgentsBody: string(agents),
			QueueOffset: query.queueOffset, QueueLimit: query.queueLimit,
			AgentOffset: query.agentOffset, AgentLimit: query.agentLimit,
		}, nil
	})
}

func (h *jenkinsReadHost) queueItem(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("item"), 10, 64)
	if err != nil {
		WriteProblem(c.Writer, core.Error{Kind: core.Invalid, Detail: "invalid Jenkins queue item"})
		return
	}
	h.serveJenkinsStatusRead(c, "queue_item", func(ctx context.Context, remote jenkinsReadTarget, auth jenkinsReadCredentials, failed error) (any, error) {
		target := remote.treeURL("queue/item/"+strconv.FormatUint(id, 10)+"/api/json", jenkinsQueueItemTree)
		body, err := remote.get(ctx, target, auth, "queue item")
		if err != nil {
			return nil, err
		}
		if len(body) > jenkinsWorkerFrame || !utf8.Valid(body) {
			return nil, failed
		}
		return struct {
			Operation string `json:"operation"`
			Body      string `json:"body"`
		}{"queue_item", string(body)}, nil
	})
}

func (h *jenkinsReadHost) serveJenkinsStatusRead(c *gin.Context, operation string,
	fetch func(context.Context, jenkinsReadTarget, jenkinsReadCredentials, error) (any, error),
) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), 30*time.Second)
	defer cancel()
	stop := context.AfterFunc(h.ctx, cancel)
	defer stop()
	if h.ctx.Err() != nil || ctx.Err() != nil {
		return
	}
	select {
	case h.statusReads <- struct{}{}:
		defer func() { <-h.statusReads }()
	default:
		WriteProblem(c.Writer, core.Error{Kind: core.Upstream, Detail: "Jenkins status reads are busy. Retry shortly."})
		return
	}
	result, err := h.loadJenkinsStatusRead(ctx, c.Param("id"), operation, fetch)
	if err != nil {
		WriteProblem(c.Writer, err)
		return
	}
	writeJSON(c.Writer, c.Request, http.StatusOK, result)
}

func (h *jenkinsReadHost) loadJenkinsStatusRead(ctx context.Context, id, operation string,
	fetch func(context.Context, jenkinsReadTarget, jenkinsReadCredentials, error) (any, error),
) (json.RawMessage, error) {
	controller, err := h.controller(ctx, id)
	if err != nil {
		return nil, err
	}
	worker, err := h.selectedCIWorker()
	if err != nil {
		return nil, err
	}
	remote, err := h.jenkinsReadTarget(controller)
	if err != nil {
		return nil, err
	}
	credentials, err := h.jenkinsCredentials(controller)
	if err != nil {
		return nil, err
	}
	failed := core.Error{Kind: core.Upstream, Detail: "The installed CI worker could not decode the Jenkins status reply."}
	input, err := fetch(ctx, remote, credentials, failed)
	if err != nil {
		return nil, err
	}
	return telemetry.MeasureResult(ctx, "plugin.ci."+operation, func(ctx context.Context) (json.RawMessage, error) {
		return h.projectJenkinsRead(ctx, worker, input, failed)
	})
}

func (remote jenkinsReadTarget) treeURL(path, tree string) *url.URL {
	target := *remote.base
	target.Path += path
	target.RawPath = remote.base.EscapedPath() + path
	target.RawQuery = url.Values{"tree": {tree}}.Encode()
	return &target
}

func (remote jenkinsReadTarget) getStatus(ctx context.Context, auth jenkinsReadCredentials, queueTree, agentTree string) ([]byte, []byte, error) {
	type outcome struct {
		body []byte
		err  error
	}
	queue := make(chan outcome, 1)
	go func() {
		body, err := remote.get(ctx, remote.treeURL("queue/api/json", queueTree), auth, "queue")
		queue <- outcome{body, err}
	}()
	agents, agentErr := remote.get(ctx, remote.treeURL("computer/api/json", agentTree), auth, "agents")
	queueReply := <-queue
	if queueReply.err != nil {
		return nil, nil, queueReply.err
	}
	return queueReply.body, agents, agentErr
}
