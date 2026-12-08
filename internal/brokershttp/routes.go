package brokershttp

import (
	"net/http"
	"otto/internal/auth"
	"otto/internal/brokers"
	"otto/internal/orderedjson"
)

func value[T any](v T, e error) (any, error) { return v, e }

type params = map[string]string

func (h *Handler) read(path string, run func(*http.Request, params) (any, error)) {
	h.add("GET", path, func(w http.ResponseWriter, r *http.Request, a auth.Context, p params) {
		if _, e := h.authorize(r, a, p["id"], auth.Viewer); e != nil {
			problem(w, r, e)
			return
		}
		v, e := run(r, p)
		respond(w, r, 200, v, e)
	})
}
func (h *Handler) register() {
	s := h.o.Service
	base := "/brokers/clusters/{id}"
	h.add("GET", "/workspaces/{wid}/brokers/clusters", func(w http.ResponseWriter, r *http.Request, a auth.Context, p params) {
		if e := h.o.Roles.Check(r.Context(), a.EffectiveUser, p["wid"], auth.Viewer); e != nil {
			problem(w, r, e)
			return
		}
		v, e := s.ListClusters(r.Context(), p["wid"])
		respond(w, r, 200, v, e)
	})
	h.add("POST", "/workspaces/{wid}/brokers/clusters", func(w http.ResponseWriter, r *http.Request, a auth.Context, p params) {
		var req brokers.UpsertClusterReq
		if !decode(w, r, &req) {
			return
		}
		if e := h.o.Roles.Check(r.Context(), a.EffectiveUser, p["wid"], auth.Editor); e != nil {
			problem(w, r, e)
			return
		}
		v, e := s.CreateCluster(r.Context(), nil, a.EffectiveUser.ID, req)
		respond(w, r, 201, v, e)
	})
	h.read(base, func(r *http.Request, p params) (any, error) { return value(s.GetCluster(r.Context(), p["id"])) })
	h.add("PATCH", base, func(w http.ResponseWriter, r *http.Request, a auth.Context, p params) {
		var req brokers.UpsertClusterReq
		if !decode(w, r, &req) {
			return
		}
		if _, e := h.authorize(r, a, p["id"], auth.Editor); e != nil {
			problem(w, r, e)
			return
		}
		v, e := s.UpdateCluster(r.Context(), p["id"], req)
		respond(w, r, 200, v, e)
	})
	h.add("DELETE", base, func(w http.ResponseWriter, r *http.Request, a auth.Context, p params) {
		if _, e := h.authorize(r, a, p["id"], auth.Editor); e != nil {
			problem(w, r, e)
			return
		}
		if e := s.DeleteCluster(r.Context(), p["id"]); e != nil {
			problem(w, r, e)
			return
		}
		w.WriteHeader(204)
	})
	h.add("POST", base+"/test", func(w http.ResponseWriter, r *http.Request, a auth.Context, p params) {
		if _, e := h.authorize(r, a, p["id"], auth.Editor); e != nil {
			problem(w, r, e)
			return
		}
		v, e := s.Test(r.Context(), p["id"])
		respond(w, r, 200, v, e)
	})
	h.read(base+"/overview", func(r *http.Request, p params) (any, error) { return value(s.Overview(r.Context(), p["id"])) })
	h.read(base+"/metrics", func(r *http.Request, p params) (any, error) { return value(s.Metrics(r.Context(), p["id"])) })
	h.read(base+"/topics", func(r *http.Request, p params) (any, error) { return value(s.ListTopics(r.Context(), p["id"])) })
	h.add("POST", base+"/topics", func(w http.ResponseWriter, r *http.Request, a auth.Context, p params) {
		var req brokers.CreateTopicReq
		if !decode(w, r, &req) {
			return
		}
		row, e := h.authorize(r, a, p["id"], auth.Editor)
		if e == nil {
			e = guard(row, req.Confirm)
		}
		if e != nil {
			problem(w, r, e)
			return
		}
		v, e := s.CreateTopic(r.Context(), p["id"], req)
		respond(w, r, 201, v, e)
	})
	h.read(base+"/topics/{topic}", func(r *http.Request, p params) (any, error) {
		return value(s.TopicDetail(r.Context(), p["id"], p["topic"]))
	})
	h.read(base+"/topics/{topic}/stats", func(r *http.Request, p params) (any, error) {
		return value(s.TopicStats(r.Context(), p["id"], p["topic"]))
	})
	h.add("POST", base+"/topics/stats", func(w http.ResponseWriter, r *http.Request, a auth.Context, p params) {
		var req brokers.BatchStatsReq
		if !decode(w, r, &req) {
			return
		}
		if _, e := h.authorize(r, a, p["id"], auth.Viewer); e != nil {
			problem(w, r, e)
			return
		}
		if len(req.Names) > 500 {
			problem(w, r, invalid("batch stats: at most 500 names per call"))
			return
		}
		v, e := s.BatchTopicStats(r.Context(), p["id"], req.Names)
		respond(w, r, 200, v, e)
	})
	h.add("DELETE", base+"/topics/{topic}", func(w http.ResponseWriter, r *http.Request, a auth.Context, p params) {
		confirmed, ok := queryBool(w, r, "confirm")
		if !ok {
			return
		}
		row, e := h.authorize(r, a, p["id"], auth.Editor)
		if e == nil {
			e = guard(row, confirmed)
		}
		if e != nil {
			problem(w, r, e)
			return
		}
		if e = s.DeleteTopic(r.Context(), p["id"], p["topic"]); e != nil {
			problem(w, r, e)
			return
		}
		s.AuditWrite(r.Context(), p["id"], a.EffectiveUser.ID, "delete_topic", map[string]any{"topic": p["topic"]})
		w.WriteHeader(204)
	})
	h.read(base+"/topics/{topic}/configs", func(r *http.Request, p params) (any, error) {
		return value(s.TopicConfigs(r.Context(), p["id"], p["topic"]))
	})
	h.add("PUT", base+"/topics/{topic}/configs", func(w http.ResponseWriter, r *http.Request, a auth.Context, p params) {
		var req brokers.AlterConfigsReq
		if !decode(w, r, &req) {
			return
		}
		row, e := h.authorize(r, a, p["id"], auth.Editor)
		if e == nil {
			e = guard(row, req.Confirm)
		}
		if e != nil {
			problem(w, r, e)
			return
		}
		v, e := s.AlterConfigs(r.Context(), p["id"], p["topic"], req.Configs)
		if e != nil {
			problem(w, r, e)
			return
		}
		s.AuditWrite(r.Context(), p["id"], a.EffectiveUser.ID, "alter_configs", configurationAudit(p["topic"], len(req.Configs)))
		write(w, r, 200, v)
	})
	h.add("POST", base+"/topics/{topic}/consume", func(w http.ResponseWriter, r *http.Request, a auth.Context, p params) {
		var req brokers.ConsumeHTTPReq
		if !decode(w, r, &req) {
			return
		}
		if _, e := h.authorize(r, a, p["id"], auth.Viewer); e != nil {
			problem(w, r, e)
			return
		}
		v, e := s.ConsumeWith(r.Context(), p["id"], p["topic"], req.Req, req.Opts)
		respond(w, r, 200, v, e)
	})
	h.add("POST", base+"/topics/{topic}/produce", func(w http.ResponseWriter, r *http.Request, a auth.Context, p params) {
		var req brokers.ProduceReq
		if !decode(w, r, &req) {
			return
		}
		row, e := h.authorize(r, a, p["id"], auth.Editor)
		if e == nil {
			e = guard(row, req.Confirm)
		}
		if e != nil {
			problem(w, r, e)
			return
		}
		v, e := s.Produce(r.Context(), p["id"], p["topic"], req)
		if e != nil {
			problem(w, r, e)
			return
		}
		s.AuditWrite(r.Context(), p["id"], a.EffectiveUser.ID, "produce", map[string]any{"topic": p["topic"]})
		write(w, r, 200, v)
	})
	h.add("GET", base+"/groups", h.handleListGroups)
	h.read(base+"/groups/{group}", func(r *http.Request, p params) (any, error) {
		return value(s.DescribeGroup(r.Context(), p["id"], p["group"]))
	})
	h.add("POST", base+"/groups/{group}/reset", func(w http.ResponseWriter, r *http.Request, a auth.Context, p params) {
		dry, ok := queryBool(w, r, "dry_run")
		if !ok {
			return
		}
		var req brokers.GroupResetReq
		if !decode(w, r, &req) {
			return
		}
		row, e := h.authorize(r, a, p["id"], auth.Editor)
		if e != nil {
			problem(w, r, e)
			return
		}
		if dry {
			v, e := s.DryRunReset(r.Context(), p["id"], p["group"], req)
			respond(w, r, 200, v, e)
			return
		}
		if e = guard(row, req.Confirm); e != nil {
			problem(w, r, e)
			return
		}
		v, e := s.ResetGroupOffsets(r.Context(), p["id"], p["group"], req, a.EffectiveUser.ID)
		respond(w, r, 200, v, e)
	})
	h.add("POST", base+"/replay", func(w http.ResponseWriter, r *http.Request, a auth.Context, p params) {
		var req brokers.ReplayReq
		if !decode(w, r, &req) {
			return
		}
		row, e := h.authorize(r, a, p["id"], auth.Editor)
		if e == nil {
			e = guard(row, req.Confirm)
		}
		if e != nil {
			problem(w, r, e)
			return
		}
		v, e := s.ReplayOwned(r.Context(), p["id"], req, a.EffectiveUser.ID)
		respond(w, r, 201, v, e)
	})
	sr := base + "/schema-registry/subjects"
	h.add("GET", sr, h.schemaSubjects)
	h.read(sr+"/{subject}/versions", func(r *http.Request, p params) (any, error) {
		return value(s.SchemaSubjectVersions(r.Context(), p["id"], p["subject"]))
	})
	h.read(sr+"/{subject}/versions/{version}", func(r *http.Request, p params) (any, error) {
		return value(s.SchemaSubjectVersionDetail(r.Context(), p["id"], p["subject"], p["version"]))
	})
	h.add("POST", sr+"/{subject}/compatibility", func(w http.ResponseWriter, r *http.Request, a auth.Context, p params) {
		var req brokers.CompatCheckReq
		if !decode(w, r, &req) {
			return
		}
		if _, e := h.authorize(r, a, p["id"], auth.Viewer); e != nil {
			problem(w, r, e)
			return
		}
		v, e := s.SchemaCheckCompatibility(r.Context(), p["id"], p["subject"], req)
		respond(w, r, 200, v, e)
	})
	h.read(base+"/lag-alerts", func(r *http.Request, p params) (any, error) {
		return value(s.ListLagAlerts(r.Context(), p["id"], map[string]int64{}))
	})
	h.add("POST", base+"/lag-alerts", func(w http.ResponseWriter, r *http.Request, a auth.Context, p params) {
		var req brokers.NewLagAlertReq
		if !decode(w, r, &req) {
			return
		}
		if _, e := h.authorize(r, a, p["id"], auth.Editor); e != nil {
			problem(w, r, e)
			return
		}
		v, e := s.CreateLagAlert(r.Context(), p["id"], req)
		respond(w, r, 201, v, e)
	})
	h.add("DELETE", base+"/lag-alerts/{alert_id}", func(w http.ResponseWriter, r *http.Request, a auth.Context, p params) {
		if _, e := h.authorize(r, a, p["id"], auth.Editor); e != nil {
			problem(w, r, e)
			return
		}
		if e := s.DeleteLagAlertForCluster(r.Context(), p["id"], p["alert_id"]); e != nil {
			problem(w, r, e)
			return
		}
		w.WriteHeader(204)
	})
}

func configurationAudit(topic string, count int) any {
	detail := orderedjson.New()
	detail.Set("topic", topic)
	detail.Set("count", count)
	return detail
}
