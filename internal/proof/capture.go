package proof

import (
	"context"
	"fmt"
	"golang.org/x/text/cases"
	"golang.org/x/text/language"
	"otto/internal/orderedjson"
	"strings"
)

type CISummary struct {
	State  string  `json:"state"`
	Total  uint32  `json:"total"`
	Passed uint32  `json:"passed"`
	Failed uint32  `json:"failed"`
	URL    *string `json:"url"`
}
type APIEvidenceRequest struct {
	Title      string  `json:"title"`
	Method     string  `json:"method"`
	URL        string  `json:"url"`
	Status     uint16  `json:"status"`
	DurationMS *uint64 `json:"duration_ms"`
	Request    *string `json:"request"`
	Response   *string `json:"response"`
	Metadata   any     `json:"metadata"`
}
type DBEvidenceRequest struct {
	Title    string    `json:"title"`
	Engine   *string   `json:"engine"`
	Query    *string   `json:"query"`
	Columns  *[]string `json:"columns"`
	RowCount *uint64   `json:"row_count"`
	Sample   *string   `json:"sample"`
	Error    *string   `json:"error"`
	Metadata any       `json:"metadata"`
}
type KafkaEvidenceRequest struct {
	Title        string  `json:"title"`
	Topic        string  `json:"topic"`
	MessageCount *uint64 `json:"message_count"`
	Sample       *string `json:"sample"`
	Truncated    *bool   `json:"truncated"`
	Error        *string `json:"error"`
	Metadata     any     `json:"metadata"`
}

func metadataObject(value any) *orderedjson.Object {
	raw, e := orderedjson.Marshal(value)
	if e != nil {
		return orderedjson.New()
	}
	v, _ := orderedjson.Decode(raw)
	if o, ok := v.(*orderedjson.Object); ok {
		return o
	}
	return orderedjson.New()
}
func (s *Service) AddContentArtifact(ctx context.Context, pack Pack, kind ArtifactKind, title string, content, url *string, status ArtifactStatus, extra any, by string) (Artifact, error) {
	var ref *string
	var patch *orderedjson.Object
	if url != nil {
		value := *url
		ref = &value
		patch = orderedjson.New()
		patch.Set("ref_kind", "url")
	} else if content != nil {
		stored, p := prepareContent(*content)
		ref = &stored
		patch = p
	} else {
		patch = orderedjson.New()
		patch.Set("ref_kind", "none")
	}
	return s.repo.AddArtifact(ctx, pack.ID, pack.WorkspaceID, kind, title, ref, status, mergeMetadata(extra, patch), by)
}
func (s *Service) RecordCIArtifact(ctx context.Context, pack Pack, ci CISummary) error {
	body := fmt.Sprintf("CI state: %s\nchecks: %d total · %d passed · %d failed", ci.State, ci.Total, ci.Passed, ci.Failed)
	if ci.URL != nil {
		body += "\nurl: " + *ci.URL
	}
	meta := orderedjson.New()
	meta.Set("evidence", "ci")
	meta.Set("state", ci.State)
	meta.Set("total", ci.Total)
	meta.Set("passed", ci.Passed)
	meta.Set("failed", ci.Failed)
	meta.Set("url", ci.URL)
	if _, e := s.UpsertContentArtifact(ctx, pack, ArtifactCI, "CI status", body, CIArtifactStatus(ci.State), meta, "otto"); e != nil {
		return e
	}
	_, e := s.RecomputeAndEmit(ctx, pack.ID)
	return e
}
func (s *Service) AttachAPIEvidence(ctx context.Context, pack Pack, req APIEvidenceRequest, by string) (Artifact, error) {
	body := fmt.Sprintf("%s %s\nstatus: %d", cases.Upper(language.Und).String(req.Method), req.URL, req.Status)
	if req.DurationMS != nil {
		body += fmt.Sprintf("\nduration_ms: %d", *req.DurationMS)
	}
	if req.Request != nil {
		body += "\n\n--- request ---\n" + *req.Request
	}
	if req.Response != nil {
		body += "\n\n--- response ---\n" + *req.Response
	}
	meta := orderedjson.New()
	meta.Set("evidence", "api")
	meta.Set("method", req.Method)
	meta.Set("url", req.URL)
	meta.Set("http_status", req.Status)
	meta.Set("duration_ms", req.DurationMS)
	a, e := s.AddContentArtifact(ctx, pack, ArtifactAPI, req.Title, &body, nil, HTTPEvidenceStatus(req.Status), mergeMetadata(meta, metadataObject(req.Metadata)), by)
	if e != nil {
		return Artifact{}, e
	}
	_, e = s.RecomputeAndEmit(ctx, pack.ID)
	return a, e
}
func (s *Service) AttachDBEvidence(ctx context.Context, pack Pack, req DBEvidenceRequest, by string) (Artifact, error) {
	body := ""
	if req.Engine != nil {
		body += "engine: " + *req.Engine + "\n"
	}
	if req.Query != nil {
		body += "query: " + *req.Query + "\n"
	}
	if req.Columns != nil {
		body += "columns: " + strings.Join(*req.Columns, ", ") + "\n"
	}
	if req.RowCount != nil {
		body += fmt.Sprintf("rows: %d\n", *req.RowCount)
	}
	if req.Sample != nil {
		body += "\n--- sample ---\n" + *req.Sample
	}
	if req.Error != nil {
		body += "\n--- error ---\n" + *req.Error
	}
	meta := orderedjson.New()
	meta.Set("evidence", "db")
	meta.Set("engine", req.Engine)
	meta.Set("row_count", req.RowCount)
	meta.Set("columns", req.Columns)
	a, e := s.AddContentArtifact(ctx, pack, ArtifactDB, req.Title, &body, nil, ReadEvidenceStatus(req.Error != nil), mergeMetadata(meta, metadataObject(req.Metadata)), by)
	if e != nil {
		return Artifact{}, e
	}
	_, e = s.RecomputeAndEmit(ctx, pack.ID)
	return a, e
}
func (s *Service) AttachKafkaEvidence(ctx context.Context, pack Pack, req KafkaEvidenceRequest, by string) (Artifact, error) {
	count := uint64(0)
	if req.MessageCount != nil {
		count = *req.MessageCount
	}
	status := ArtifactInfo
	if req.Error != nil {
		status = ArtifactFailed
	} else if count > 0 {
		status = ArtifactPassed
	}
	body := fmt.Sprintf("topic: %s\nmessages: %d\n", req.Topic, count)
	if req.Truncated != nil && *req.Truncated {
		body += "(truncated)\n"
	}
	if req.Sample != nil {
		body += "\n--- sample ---\n" + *req.Sample
	}
	if req.Error != nil {
		body += "\n--- error ---\n" + *req.Error
	}
	meta := orderedjson.New()
	meta.Set("evidence", "kafka")
	meta.Set("topic", req.Topic)
	meta.Set("message_count", count)
	meta.Set("truncated", req.Truncated)
	a, e := s.AddContentArtifact(ctx, pack, ArtifactKafka, req.Title, &body, nil, status, mergeMetadata(meta, metadataObject(req.Metadata)), by)
	if e != nil {
		return Artifact{}, e
	}
	_, e = s.RecomputeAndEmit(ctx, pack.ID)
	return a, e
}
